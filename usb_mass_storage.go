package kvm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/pion/webrtc/v4"
)

var imagesFolder = DataPath("images")

func initImagesFolder() error {
	err := os.MkdirAll(imagesFolder, 0755)
	if err != nil {
		return fmt.Errorf("failed to create images folder: %w", err)
	}
	return nil
}

// Only local, read-only disk images are exposed to the USB host.
type VirtualMediaState struct {
	Source   string `json:"source"`
	Mode     string `json:"mode"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

// Caller owns usbLifecycle. Never use a cached filename to decide whether
// a USB operation can disconnect the host.
func mountedMedia() (*VirtualMediaState, error) {
	file, err := gadget.Image()
	if err != nil || file == "" {
		return nil, err
	}
	state := &VirtualMediaState{Source: "Storage", Mode: "Disk", Filename: filepath.Base(file)}
	if info, err := os.Stat(file); err == nil {
		state.Size = info.Size()
	}
	return state, nil
}

func rpcGetVirtualMediaState() (*VirtualMediaState, error) {
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	return mountedMedia()
}

func rpcUnmountImage() error {
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	file, err := gadget.Image()
	if err != nil || file == "" {
		return err
	}
	if err = gadget.SetImage(""); err != nil {
		events.Note("media.failed", mediaLabel(file))
		return err
	}
	events.Note("media.unmounted", mediaLabel(file))
	return nil
}

func rpcMountWithStorage(filename, mode string) error {
	if mode != "Disk" {
		return errors.New("only disk mode is supported")
	}
	name, err := sanitizeFilename(filename)
	if err != nil {
		return err
	}
	if strings.HasSuffix(name, ".incomplete") || strings.ContainsAny(name, "\r\n") {
		return errors.New("invalid image filename")
	}
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	file := filepath.Join(imagesFolder, name)
	info, err := os.Lstat(file)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("expected a nonempty local image file")
	}
	if err = gadget.SetImage(file); err != nil {
		events.Note("media.failed", name)
		return err
	}
	events.Note("media.mounted", name)
	return nil
}

type StorageSpace struct {
	BytesUsed int64 `json:"bytesUsed"`
	BytesFree int64 `json:"bytesFree"`
}

func rpcGetStorageSpace() (*StorageSpace, error) {
	var stat syscall.Statfs_t
	err := syscall.Statfs(imagesFolder, &stat)
	if err != nil {
		return nil, fmt.Errorf("failed to get storage stats: %v", err)
	}

	totalSpace := stat.Blocks * uint64(stat.Bsize)
	freeSpace := stat.Bfree * uint64(stat.Bsize)
	usedSpace := totalSpace - freeSpace

	return &StorageSpace{
		BytesUsed: int64(usedSpace),
		BytesFree: int64(freeSpace),
	}, nil
}

type StorageFile struct {
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
}

type StorageFiles struct {
	Files []StorageFile `json:"files"`
}

func rpcListStorageFiles() (*StorageFiles, error) {
	files, err := os.ReadDir(imagesFolder)
	if err != nil {
		return nil, fmt.Errorf("failed to read directory: %v", err)
	}

	storageFiles := make([]StorageFile, 0)
	for _, file := range files {
		if file.IsDir() {
			continue
		}

		info, err := file.Info()
		if err != nil {
			return nil, fmt.Errorf("failed to get file info: %v", err)
		}

		storageFiles = append(storageFiles, StorageFile{
			Filename:  file.Name(),
			Size:      info.Size(),
			CreatedAt: info.ModTime(),
		})
	}

	return &StorageFiles{Files: storageFiles}, nil
}

func sanitizeFilename(filename string) (string, error) {
	cleanPath := filepath.Clean(filename)
	if filepath.IsAbs(cleanPath) || strings.Contains(cleanPath, "..") {
		return "", errors.New("invalid filename")
	}
	sanitized := filepath.Base(cleanPath)
	if sanitized == "." || sanitized == string(filepath.Separator) {
		return "", errors.New("invalid filename")
	}
	return sanitized, nil
}

func rpcDeleteStorageFile(filename string) error {
	sanitizedFilename, err := sanitizeFilename(filename)
	if err != nil {
		return err
	}

	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	fullPath := filepath.Join(imagesFolder, sanitizedFilename)
	mounted, err := gadget.Image()
	if err != nil {
		return err
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		return err
	}
	if mounted != "" {
		active, statErr := os.Stat(mounted)
		if mounted == fullPath || (statErr == nil && os.SameFile(info, active)) {
			return errors.New("unmount the image before deleting it")
		}
	}

	err = os.Remove(fullPath)
	if err != nil {
		return fmt.Errorf("failed to delete file: %v", err)
	}

	return nil
}

type StorageFileUpload struct {
	AlreadyUploadedBytes int64  `json:"alreadyUploadedBytes"`
	DataChannel          string `json:"dataChannel"`
}

const uploadIdPrefix = "upload_"

func rpcStartStorageFileUpload(filename string, size int64) (*StorageFileUpload, error) {
	sanitizedFilename, err := sanitizeFilename(filename)
	if err != nil {
		return nil, err
	}

	filePath := path.Join(imagesFolder, sanitizedFilename)
	uploadPath := filePath + ".incomplete"

	if _, err := os.Stat(filePath); err == nil {
		return nil, fmt.Errorf("file already exists: %s", sanitizedFilename)
	}

	var alreadyUploadedBytes int64 = 0
	if stat, err := os.Stat(uploadPath); err == nil {
		alreadyUploadedBytes = stat.Size()
	}

	uploadId := uploadIdPrefix + uuid.New().String()
	file, err := os.OpenFile(uploadPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to open file for upload: %v", err)
	}
	pendingUploadsMutex.Lock()
	pendingUploads[uploadId] = pendingUpload{
		File:                 file,
		Size:                 size,
		AlreadyUploadedBytes: alreadyUploadedBytes,
	}
	pendingUploadsMutex.Unlock()
	return &StorageFileUpload{
		AlreadyUploadedBytes: alreadyUploadedBytes,
		DataChannel:          uploadId,
	}, nil
}

type pendingUpload struct {
	File                 *os.File
	Size                 int64
	AlreadyUploadedBytes int64
}

var pendingUploads = make(map[string]pendingUpload)
var pendingUploadsMutex sync.Mutex

type UploadProgress struct {
	Size                 int64
	AlreadyUploadedBytes int64
}

func (u pendingUpload) finish(uploadId string, totalBytesWritten int64) {
	u.File.Close()
	if totalBytesWritten == u.Size {
		newName := strings.TrimSuffix(u.File.Name(), ".incomplete")
		err := os.Rename(u.File.Name(), newName)
		if err != nil {
			logger.Warn().Err(err).Str("uploadId", uploadId).Msg("failed to rename uploaded file")
		} else {
			logger.Debug().Str("uploadId", uploadId).Str("newName", newName).Msg("successfully renamed uploaded file")
		}
	} else {
		logger.Warn().Str("uploadId", uploadId).Msg("uploaded ended before the complete file received")
	}
	pendingUploadsMutex.Lock()
	delete(pendingUploads, uploadId)
	pendingUploadsMutex.Unlock()
}

// Register handlers before Pion starts the read loop. A canceled upload
// keeps its partial file for resume, but releases the writer and channel.
func (s *Session) handleUploadChannel(d *webrtc.DataChannel) {
	id := d.Label()
	pendingUploadsMutex.Lock()
	upload, ok := pendingUploads[id]
	pendingUploadsMutex.Unlock()
	if !ok {
		_ = d.Close()
		return
	}

	chunks := make(chan []byte)
	finished := make(chan struct{})
	closed := make(chan struct{})
	d.OnClose(func() { close(closed) })
	d.OnMessage(func(msg webrtc.DataChannelMessage) {
		select {
		case chunks <- msg.Data:
		case <-finished:
		}
	})
	go func() {
		defer d.Close()
		defer close(finished)
		written := upload.AlreadyUploadedBytes
		defer func() { upload.finish(id, written) }()
		lastProgress := time.Now()
		for written < upload.Size {
			select {
			case <-s.done:
				return
			case <-closed:
				return
			case chunk := <-chunks:
				if getCurrentSession() != s {
					return
				}
				n, err := upload.File.Write(chunk)
				if err != nil {
					logger.Warn().Err(err).Str("uploadId", id).Msg("failed to write upload")
					return
				}
				written += int64(n)
				if written >= upload.Size || time.Since(lastProgress) >= 200*time.Millisecond {
					progress, _ := json.Marshal(UploadProgress{Size: upload.Size, AlreadyUploadedBytes: written})
					if err := d.SendText(string(progress)); err != nil {
						return
					}
					lastProgress = time.Now()
				}
			}
		}
	}()
}

func handleUploadHttp(c *gin.Context) {
	uploadId := c.Query("uploadId")
	pendingUploadsMutex.Lock()
	pendingUpload, ok := pendingUploads[uploadId]
	pendingUploadsMutex.Unlock()
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Upload not found"})
		return
	}

	totalBytesWritten := pendingUpload.AlreadyUploadedBytes
	defer func() { pendingUpload.finish(uploadId, totalBytesWritten) }()

	reader := c.Request.Body
	buffer := make([]byte, 32*1024)
	for {
		n, err := reader.Read(buffer)
		if err != nil && err != io.EOF {
			logger.Warn().Err(err).Str("uploadId", uploadId).Msg("failed to read from request body")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read upload data"})
			return
		}

		if n > 0 {
			bytesWritten, err := pendingUpload.File.Write(buffer[:n])
			if err != nil {
				logger.Warn().Err(err).Str("uploadId", uploadId).Msg("failed to write to file")
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to write upload data"})
				return
			}
			totalBytesWritten += int64(bytesWritten)
		}

		if err == io.EOF {
			break
		}
	}

	c.JSON(http.StatusOK, gin.H{"message": "Upload completed"})
}

func startUpload(p rpcParams) (any, error) {
	var filename string
	var size int64
	if err := p.bind(rpcField{"filename", &filename}, rpcField{"size", &size}); err != nil {
		return nil, err
	}
	return rpcStartStorageFileUpload(filename, size)
}

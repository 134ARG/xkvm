package hostevents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	segmentSize = 128 << 10
	pageSize    = 50
	pageBytes   = 12 << 10 // leave space for the JSON-RPC envelope
)

// Only segment metadata is resident. Names preserve append order even after
// a wall clock correction. One segment is small enough to read backwards.
type segment struct {
	path                        string
	first, last, earliest, size int64
	count                       int
}
type store struct {
	dir            string
	cfg            Config
	segments       []segment
	lastID         int64
	loaded, failed bool
	writeFailed    bool
}

func (s *segment) add(e Event, n int) {
	if s.count == 0 {
		s.first = e.ID
		s.earliest = e.At
	}
	s.last = e.ID
	s.earliest = min(s.earliest, e.At)
	s.size += int64(n)
	s.count++
}

func (s *store) maintain(now time.Time) {
	if !s.loaded {
		if err := s.load(); err != nil {
			s.failed = true
			return
		}
	}
	cutoff := now.Add(-time.Duration(s.cfg.MaxDays) * 24 * time.Hour).UnixMilli()
	for i := range s.segments {
		seg := &s.segments[i]
		if seg.earliest < cutoff {
			if err := seg.recover(cutoff); err != nil {
				s.failed = true
				return
			}
		}
	}
	s.failed = s.trim() != nil
}

func (s *store) load() error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	s.segments = nil
	for _, file := range files {
		var id int64
		if !file.Type().IsRegular() {
			continue
		}
		if _, err := fmt.Sscanf(file.Name(), "events-%d.jsonl", &id); err != nil || file.Name() != filename(id) {
			continue
		}
		seg := segment{path: filepath.Join(s.dir, file.Name())}
		if err := seg.recover(0); err != nil {
			return err
		}
		s.lastID = max(s.lastID, seg.last)
		if seg.count == 0 {
			if err := os.Remove(seg.path); err != nil {
				return err
			}
			continue
		}
		s.segments = append(s.segments, seg)
	}
	s.loaded = true
	return nil
}

func filename(id int64) string { return fmt.Sprintf("events-%016d.jsonl", id) }

// An interrupted append can leave a partial last line. Keep complete valid
// records, atomically replacing only segments needing recovery or age pruning.
func (s *segment) recover(cutoff int64) error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	next := segment{path: s.path}
	kept := make([]byte, 0, len(data))
	rest := data
	for len(rest) > 0 {
		line, tail, complete := bytes.Cut(rest, []byte{'\n'})
		rest = tail
		var e Event
		if !complete || json.Unmarshal(line, &e) != nil || e.ID <= next.last || e.Kind == "" || e.At < cutoff {
			continue
		}
		next.add(e, len(line)+1)
		kept = append(kept, line...)
		kept = append(kept, '\n')
	}
	if len(kept) != len(data) && len(kept) > 0 {
		tmp := s.path + ".tmp"
		if err := writeFile(tmp, kept, os.O_TRUNC); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, s.path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	*s = next
	return nil
}

func (s *store) trim() error {
	budget := int64(s.cfg.MaxMiB) << 20
	for i := len(s.segments) - 1; i >= 0; i-- {
		seg := s.segments[i]
		budget -= seg.size
		if seg.count > 0 && budget >= 0 {
			continue
		}
		if err := os.Remove(seg.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		s.segments = append(s.segments[:i], s.segments[i+1:]...)
	}
	return nil
}

func (s *store) append(e Event) error {
	if !s.loaded {
		if err := s.load(); err != nil {
			return err
		}
	}
	// IDs remain unique within the log and exactly representable in JS.
	e.ID = max(s.lastID+1, e.At*1000)
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	idx := len(s.segments) - 1
	fresh := idx < 0 || s.segments[idx].size+int64(len(data)) > segmentSize
	var seg segment
	if fresh {
		seg.path = filepath.Join(s.dir, filename(e.ID))
	} else {
		seg = s.segments[idx]
	}
	if err := writeFile(seg.path, data, os.O_APPEND); err != nil {
		// Re-index before the next append rather than concatenating onto a torn line.
		s.loaded = false
		return err
	}
	seg.add(e, len(data))
	s.lastID = e.ID
	if fresh {
		s.segments = append(s.segments, seg)
	} else {
		s.segments[idx] = seg
	}
	return s.trim()
}

func writeFile(path string, data []byte, mode int) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|mode, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (s *store) page(q Query) Page {
	p := Page{Config: s.cfg, Events: []Event{}, StorageError: s.failed || s.writeFailed}
	if !s.loaded {
		return p
	}
	for _, seg := range s.segments {
		p.Bytes += seg.size
		p.Count += seg.count
		if p.Oldest == 0 {
			p.Oldest = seg.first
		}
	}
	if q.StatusOnly || q.After >= s.lastID {
		return p
	}
	n := sort.Search(len(s.segments), func(i int) bool { return q.Before > 0 && s.segments[i].first >= q.Before })
	size := 0
	for i := n - 1; i >= 0; i-- {
		seg := s.segments[i]
		if seg.last <= q.After {
			break
		}
		data, err := os.ReadFile(seg.path)
		if err != nil {
			p.StorageError = true
			return p
		}
		for len(data) > 0 {
			data = bytes.TrimSuffix(data, []byte{'\n'})
			start := bytes.LastIndexByte(data, '\n') + 1
			line := data[start:]
			data = data[:start]
			var e Event
			if json.Unmarshal(line, &e) != nil || q.Before > 0 && e.ID >= q.Before {
				continue
			}
			if e.ID <= q.After {
				return p
			}
			size += len(line)
			if len(p.Events) == pageSize || size > pageBytes {
				p.More = true
				return p
			}
			p.Events = append(p.Events, e)
		}
	}
	return p
}

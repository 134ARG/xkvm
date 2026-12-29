package kvm

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/134ARG/xkvm/internal/websecure"
)

var tlsStorePath = ConfigPath("tls")

const (
	webSecureListen                  = ":443"
	webSecureSelfSignedDefaultDomain = "xkvm.local"
	webSecureSelfSignedCAName        = "XKVM Self-Signed CA"
	webSecureSelfSignedOrganization  = "XKVM"
	webSecureSelfSignedOU            = "XKVM Self-Signed"
	webSecureCustomCertificateName   = "user-defined"
)

var (
	tlsMu      sync.Mutex
	certStore  *websecure.CertStore
	certSigner *websecure.SelfSigner
)

type TLSState struct {
	Mode        string `json:"mode"`
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"privateKey"`
}

func initCertStore() {
	if certStore != nil {
		websecureLogger.Warn().Msg("TLS store already initialized, it should not be initialized again")
		return
	}
	certStore = websecure.NewCertStore(tlsStorePath, websecureLogger)
	certStore.LoadCertificates()

	certSigner = websecure.NewSelfSigner(
		certStore,
		websecureLogger,
		webSecureSelfSignedDefaultDomain,
		webSecureSelfSignedOrganization,
		webSecureSelfSignedOU,
		webSecureSelfSignedCAName,
	)
}

func getCertificate(info *tls.ClientHelloInfo) (*tls.Certificate, error) {
	tlsMu.Lock()
	defer tlsMu.Unlock()
	switch currentConfig().Web.TLSMode {
	case "self-signed":
		return certSigner.GetCertificate(info)
	case "custom":
		return certStore.GetCertificate(webSecureCustomCertificateName), nil
	}

	websecureLogger.Info().Msg("TLS mode is disabled but WebSecure is running, returning nil")
	return nil, nil
}

func getTLSState() TLSState {
	s := TLSState{}
	tlsMu.Lock()
	defer tlsMu.Unlock()
	switch currentConfig().Web.TLSMode {
	case "", "disabled":
		s.Mode = "disabled"
	case "custom":
		s.Mode = "custom"
		if certStore == nil {
			initCertStore()
		}
		cert := certStore.GetCertificate(webSecureCustomCertificateName)
		if cert != nil {
			var certPEM []byte
			// convert to pem format
			for _, c := range cert.Certificate {
				block := pem.Block{
					Type:  "CERTIFICATE",
					Bytes: c,
				}

				certPEM = append(certPEM, pem.EncodeToMemory(&block)...)
			}
			s.Certificate = string(certPEM)
		}
	case "self-signed":
		s.Mode = "self-signed"
	}

	return s
}

func setTLSState(s TLSState) error {
	mode := s.Mode
	switch mode {
	case "disabled":
		mode = ""
	case "custom":
		// Validate before committing, but don't replace a live certificate if
		// the main configuration cannot be written.
		if _, err := tls.X509KeyPair([]byte(s.Certificate), []byte(s.PrivateKey)); err != nil {
			return fmt.Errorf("invalid TLS certificate: %w", err)
		}
	case "self-signed":
	default:
		return fmt.Errorf("invalid TLS mode: %s", s.Mode)
	}

	tlsMu.Lock()
	defer tlsMu.Unlock()
	if err := updateConfig(func(c *Config) error {
		c.Web.TLSMode = mode
		return nil
	}); err != nil {
		return err
	}
	if mode == "custom" {
		if certStore == nil {
			initCertStore()
		}
		if err, _ := certStore.ValidateAndSaveCertificate(webSecureCustomCertificateName, s.Certificate, s.PrivateKey, true); err != nil {
			return fmt.Errorf("failed to save certificate: %w", err)
		}
	}
	// The server loop always reads the latest committed mode.
	select {
	case tlsChanged <- struct{}{}:
	default:
	}
	return nil
}

var tlsChanged = make(chan struct{}, 1)

// One owner for listener transitions, including changes made in quick succession.
func RunWebSecureServer() {
	var server *http.Server
	for {
		tlsMu.Lock()
		enabled := currentConfig().Web.TLSMode != ""
		if enabled && certStore == nil {
			initCertStore()
		}
		tlsMu.Unlock()

		if enabled && server == nil {
			server = &http.Server{
				Addr:      webSecureListen,
				Handler:   setupRouter(),
				TLSConfig: &tls.Config{MaxVersion: tls.VersionTLS13, GetCertificate: getCertificate},
			}
			go func(s *http.Server) {
				websecureLogger.Info().Str("listen", s.Addr).Msg("Starting websecure server")
				if err := s.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
					panic(err)
				}
			}(server)
		} else if !enabled && server != nil {
			if err := server.Shutdown(context.Background()); err != nil {
				websecureLogger.Error().Err(err).Msg("failed to shut down websecure server")
			}
			server = nil
		}
		<-tlsChanged
	}
}

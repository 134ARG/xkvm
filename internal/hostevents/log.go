// Package hostevents records changes observed by the KVM itself. It has no
// dependency on a network session, the host agent or the video hot path.
package hostevents

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

type Config struct {
	Enabled bool `json:"enabled"`
	MaxDays int  `json:"max_days"`
	MaxMiB  int  `json:"max_mib"`
}

func Defaults() Config { return Config{Enabled: true, MaxDays: 30, MaxMiB: 32} }

func (c Config) Validate() error {
	if c.MaxDays < 1 || c.MaxDays > 3650 {
		return errors.New("retention must be 1–3650 days")
	}
	if c.MaxMiB < 1 || c.MaxMiB > 256 {
		return errors.New("storage limit must be 1–256 MiB")
	}
	return nil
}

// Snapshot contains only signals available on the KVM. Empty means the
// source has not been observed (or is asleep), never that the host is off.
type Snapshot struct {
	Power string `json:"power,omitempty"`
	USB   string `json:"usb,omitempty"`
	HDMI  string `json:"hdmi,omitempty"`
}

// Kind is a stable key, never translated text. Values contain only KVM
// observations: e.g. a display mode or a local image basename, not a URL.
type Event struct {
	Snapshot   Snapshot `json:"snapshot"`
	ID         int64    `json:"id"`
	At         int64    `json:"at"`
	Kind       string   `json:"kind"`
	Value      string   `json:"value,omitempty"`
	Previous   string   `json:"previous,omitempty"`
	DurationMS int64    `json:"durationMs,omitempty"`
}

type Query struct {
	StatusOnly bool  `json:"statusOnly"`
	Before     int64 `json:"before"`
	After      int64 `json:"after"`
}

type Page struct {
	Config       Config  `json:"config"`
	Events       []Event `json:"events"`
	More         bool    `json:"more"`
	Count        int     `json:"count"`
	Bytes        int64   `json:"bytes"`
	Oldest       int64   `json:"oldest"`
	Dropped      uint64  `json:"dropped"`
	StorageError bool    `json:"storageError"`
}

// The disk owner serializes appends, pruning and small cursor reads. Only
// RPC callers wait for a result; hardware callbacks never wait for I/O.
type Log struct {
	jobs    chan func(*store)
	done    chan struct{}
	once    sync.Once
	dropped atomic.Uint64
}

func Open(dir string, cfg Config) *Log {
	l := &Log{jobs: make(chan func(*store), 256), done: make(chan struct{})}
	if cfg.Validate() != nil {
		enabled := cfg.Enabled
		cfg = Defaults()
		cfg.Enabled = enabled
	}
	go func() {
		defer close(l.done)
		s := &store{dir: dir, cfg: cfg}
		s.maintain(time.Now())
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case job := <-l.jobs:
				if job == nil {
					return
				}
				job(s)
			case now := <-ticker.C:
				s.maintain(now)
			}
		}
	}()
	return l
}

func (l *Log) Record(e Event) {
	if l == nil {
		return
	}
	e.At = time.Now().UnixMilli()
	select {
	case <-l.done:
	case l.jobs <- func(s *store) {
		if s.cfg.Enabled {
			s.writeFailed = s.append(e) != nil
			if s.writeFailed {
				l.dropped.Add(1)
			}
		}
	}:
	default:
		l.dropped.Add(1)
	}
}

func (l *Log) request(q Query, cfg *Config) (Page, error) {
	closed := errors.New("host event log unavailable")
	if l == nil {
		return Page{}, closed
	}
	reply := make(chan Page, 1)
	select {
	case <-l.done:
		return Page{}, closed
	case l.jobs <- func(s *store) {
		if cfg != nil {
			s.cfg = *cfg
		}
		s.maintain(time.Now())
		p := s.page(q)
		p.Dropped = l.dropped.Load()
		reply <- p
	}:
	}
	select {
	case p := <-reply:
		return p, nil
	case <-l.done:
		return Page{}, closed
	}
}

func (l *Log) Page(q Query) (Page, error) { return l.request(q, nil) }
func (l *Log) Configure(c Config) (Page, error) {
	if err := c.Validate(); err != nil {
		return Page{}, err
	}
	return l.request(Query{StatusOnly: true}, &c)
}

func (l *Log) Close() {
	if l == nil {
		return
	}
	l.once.Do(func() { l.jobs <- nil })
	<-l.done
}

package diagnostics

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// RotatingLog is a size-capped append-only log. When the active file would
// exceed MaxBytes it is renamed to <name>.1, older files shift up, and files
// beyond Keep are removed. Total disk use is bounded by roughly
// MaxBytes*(Keep+1).
type RotatingLog struct {
	Path     string
	MaxBytes int64
	Keep     int

	mu sync.Mutex
}

func (l *RotatingLog) Write(entry []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o700); err != nil {
		return err
	}
	if info, err := os.Stat(l.Path); err == nil && info.Size() > 0 && info.Size()+int64(len(entry)) > l.MaxBytes {
		if err := l.rotate(); err != nil {
			return err
		}
	}
	if int64(len(entry)) > l.MaxBytes {
		entry = entry[:l.MaxBytes]
	}
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(entry)
	return errJoin(err, f.Close())
}

func (l *RotatingLog) rotate() error {
	keep := max(l.Keep, 0)
	os.Remove(fmt.Sprintf("%s.%d", l.Path, keep))
	for i := keep - 1; i >= 1; i-- {
		if err := os.Rename(fmt.Sprintf("%s.%d", l.Path, i), fmt.Sprintf("%s.%d", l.Path, i+1)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if keep == 0 {
		return os.Remove(l.Path)
	}
	return os.Rename(l.Path, l.Path+".1")
}

func errJoin(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

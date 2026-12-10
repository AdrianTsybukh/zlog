package source

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// filePollInterval controls how frequently watch mode checks for appended data,
// truncation, or rotation without adding external filesystem-watcher dependencies.
const filePollInterval = 100 * time.Millisecond

type FileSource struct {
	path  string
	watch bool
}

func NewFileSource(path string, watch bool) *FileSource {
	return &FileSource{
		path:  path,
		watch: watch,
	}
}

func (s *FileSource) Stream(ctx context.Context, out chan<- string) error {
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()

	reader := bufio.NewReaderSize(f, initialBufSize)
	var partial strings.Builder

	for {
		chunk, err := reader.ReadString('\n')
		if len(chunk) > 0 {
			if err == nil {
				partial.WriteString(chunk)
				line := strings.TrimRight(partial.String(), "\r\n")
				partial.Reset()
				if sendErr := sendLine(ctx, out, line); sendErr != nil {
					return sendErr
				}
				continue
			}
			// Hold incomplete trailing bytes until a newline arrives (or EOF in non-watch mode)
			// so concurrent writers do not cause split log entries.
			partial.WriteString(chunk)
		}

		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) {
			return err
		}

		if !s.watch {
			if partial.Len() > 0 {
				line := strings.TrimRight(partial.String(), "\r\n")
				if sendErr := sendLine(ctx, out, line); sendErr != nil {
					return sendErr
				}
			}
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(filePollInterval):
		}

		reopened, reset, checkErr := s.checkRotationOrTruncation(f)
		if checkErr != nil {
			return checkErr
		}
		if reopened != nil {
			_ = f.Close()
			f = reopened
			reader.Reset(f)
			partial.Reset()
		} else if reset {
			reader.Reset(f)
			partial.Reset()
		}
	}
}

// checkRotationOrTruncation detects logrotate replacements and copytruncate shrinks
// so tailing continues seamlessly instead of stalling past the new EOF.
func (s *FileSource) checkRotationOrTruncation(f *os.File) (reopened *os.File, truncated bool, err error) {
	openInfo, err := f.Stat()
	if err != nil {
		return nil, false, err
	}

	if pathInfo, statErr := os.Stat(s.path); statErr == nil && !os.SameFile(openInfo, pathInfo) {
		next, openErr := os.Open(s.path)
		if openErr != nil {
			return nil, false, nil
		}
		return next, false, nil
	}

	offset, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, false, err
	}
	if openInfo.Size() < offset {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, false, err
		}
		return nil, true, nil
	}

	return nil, false, nil
}

func sendLine(ctx context.Context, out chan<- string, line string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case out <- line:
		return nil
	}
}

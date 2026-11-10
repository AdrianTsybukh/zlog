package source

import (
	"bufio"
	"context"
	"io"
)

const (
	initialBufSize = 64 * 1024
	maxBufSize     = 10 * 1024 * 1024
)

type ReaderSource struct {
	reader io.Reader
}

func NewReaderSource(r io.Reader) *ReaderSource {
	return &ReaderSource{reader: r}
}

func (s *ReaderSource) Stream(ctx context.Context, out chan<- string) error {
	scanner := bufio.NewScanner(s.reader)

	buf := make([]byte, initialBufSize)
	scanner.Buffer(buf, maxBufSize)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case out <- scanner.Text():
		}
	}

	if err := scanner.Err(); err != nil {
		return err
	}

	return nil
}

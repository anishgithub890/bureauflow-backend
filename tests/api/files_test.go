package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/stretchr/testify/require"

	"bureauflow/internal/attachment"
	"bureauflow/internal/platform/background"
	"bureauflow/internal/platform/scanner"
	"bureauflow/internal/platform/storage"
)

const bucketURL = "https://files.test/"

// fileStore stands in for the storage service. tests/files covers the real one.
type fileStore struct {
	mu                sync.Mutex
	quarantine, clean map[string][]byte
	down              bool
}

func newFileStore() *fileStore {
	return &fileStore{quarantine: map[string][]byte{}, clean: map[string][]byte{}}
}

func (s *fileStore) SignUpload(_ context.Context, key string, size int64, validFor time.Duration) (string, error) {
	return fmt.Sprintf("%s%s?size=%d&valid=%s&signature=SECRET", bucketURL, key, size, validFor), nil
}

func (s *fileStore) SignDownload(_ context.Context, key, name, contentType string, validFor time.Duration) (string, error) {
	return fmt.Sprintf("%s%s?name=%s&type=%s&valid=%s&signature=SECRET", bucketURL, key, name, contentType, validFor), nil
}

// upload does what a browser does with a signed URL.
func (s *fileStore) upload(url string, content []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quarantine[keyIn(url)] = content
}

func (s *fileStore) download(url string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clean[keyIn(url)]
}

func keyIn(url string) string {
	key, _, _ := strings.Cut(strings.TrimPrefix(url, bucketURL), "?")
	return key
}

func (s *fileStore) count() (quarantined, clean int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.quarantine), len(s.clean)
}

func (s *fileStore) do(work func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return errors.New("storage is down")
	}
	return work()
}

func (s *fileStore) ReadUploaded(_ context.Context, key string, limit int64) (content []byte, err error) {
	err = s.do(func() error {
		stored, ok := s.quarantine[key]
		if !ok {
			return storage.ErrNotFound
		}
		content = bytes.Clone(stored[:min(int64(len(stored)), limit)])
		return nil
	})
	return content, err
}

func (s *fileStore) Release(_ context.Context, key string, content []byte, _ string) error {
	return s.do(func() error { s.clean[key] = content; return nil })
}

func (s *fileStore) RemoveUploaded(_ context.Context, key string) error {
	return s.do(func() error { delete(s.quarantine, key); return nil })
}

type scan func(content []byte) (scanner.Verdict, error)

func (s scan) Scan(_ context.Context, content []byte) (scanner.Verdict, error) { return s(content) }

// ordinaryScan knows one virus and one kind of file that it cannot look into.
func ordinaryScan(content []byte) (scanner.Verdict, error) {
	switch {
	case bytes.Contains(content, []byte("VIRUS")):
		return scanner.Malicious, nil
	case bytes.Contains(content, []byte("PASSWORD")):
		return scanner.Uncheckable, nil
	default:
		return scanner.Clean, nil
	}
}

func (w worker) checker(s scan) *attachment.Checker {
	return attachment.NewChecker(w.db, w.h.files, s, slog.New(slog.NewTextHandler(w.h.logs, nil)), time.Minute)
}

// check handles all due files.
func (w worker) check(s scan) {
	w.h.t.Helper()
	require.NoError(w.h.t, background.Drain(context.Background(), w.checker(s).CheckNext))
}

var (
	pdf  = []byte("%PDF-1.7 hello")
	png  = []byte("\x89PNG\r\n\x1a\n picture")
	jpeg = []byte("\xff\xd8\xff\xe0 picture")
)

func fileInput(subject, id, name string, size int) object {
	return object{"subject_type": subject, "subject_id": id, "file_name": name, "size_bytes": size}
}

// uploaded announces and uploads a file and says so. It returns the attachment's ID and the
// upload URL.
func (c company) uploaded(p person, subject, document, name string, content []byte) (id, url string) {
	c.h.t.Helper()
	started := c.h.must(201, c.call(p, "POST", "/attachments/initiate", fileInput(subject, document, name, max(len(content), 1)))).data()
	id, url = started["attachment"].(object)["id"].(string), started["upload"].(object)["url"].(string)
	if content != nil {
		c.h.files.upload(url, content)
	}
	c.h.must(200, c.call(p, "POST", "/attachments/"+id+"/complete", nil))
	return id, url
}

func (c company) attachment(p person, id string) object {
	c.h.t.Helper()
	return c.h.must(200, c.call(p, "GET", "/attachments/"+id, nil)).data()
}

package files_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/scanner"
)

// pdfWith returns a PDF-like file with one compressed stream.
func pdfWith(t *testing.T, content io.Reader) []byte {
	t.Helper()
	var packed bytes.Buffer
	w, err := zlib.NewWriterLevel(&packed, zlib.BestSpeed)
	require.NoError(t, err)
	_, err = io.Copy(w, content)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return fmt.Appendf(nil, "%%PDF-1.4\n1 0 obj\n<</Length %d /Filter /FlateDecode>>\nstream\n%s\nendstream\nendobj\n%%%%EOF\n", packed.Len(), packed.Bytes())
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestScannerVerdicts(t *testing.T) {
	client := startScanner(t)
	locked, err := os.ReadFile("testdata/needs-password.pdf")
	require.NoError(t, err)
	bomb := pdfWith(t, io.LimitReader(zeros{}, 120<<20))
	require.Less(t, len(bomb), 1<<20)
	for name, file := range map[string]struct {
		content  []byte
		expected scanner.Verdict
	}{
		"harmless":              {pdfWith(t, bytes.NewReader([]byte("hello"))), scanner.Clean},
		"virus":                 {[]byte(eicar), scanner.Malicious},
		"virus packed in a PDF": {pdfWith(t, bytes.NewReader([]byte(eicar))), scanner.Malicious},
		"needs a password":      {locked, scanner.Uncheckable},
		"unpacks to 120 MB":     {bomb, scanner.Uncheckable},
		"the largest we accept": {append([]byte("%PDF-1.4\n"), make([]byte, 10<<20-9)...), scanner.Clean},
		"virus at the very end": {append(make([]byte, 10<<20-len(eicar)), eicar...), scanner.Malicious},
	} {
		verdict, err := client.Scan(context.Background(), file.content)
		require.NoError(t, err, name)
		assert.Equal(t, file.expected, verdict, name)
	}
}

// fakeDaemon answers every connection with reply; with "" it never answers.
func fakeDaemon(t *testing.T, reply string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = io.ReadFull(conn, make([]byte, len("zINSTREAM\x00")+4+4+4))
				if reply == "" {
					_, _ = io.Copy(io.Discard, conn)
				}
				_, _ = io.WriteString(conn, reply)
			}()
		}
	}()
	return listener.Addr().String()
}

// Anything but the exact answer for clean content must not count as clean.
func TestUnclearScannerAnswersAreErrors(t *testing.T) {
	for _, reply := range []string{
		"\x00", "OK\x00", "stream: OK but\x00", "stream: \x00", "INSTREAM size limit exceeded. ERROR\x00", "stream: OK\x00stream: X FOUND\x00",
	} {
		verdict, err := scanner.New(fakeDaemon(t, reply)).Scan(context.Background(), []byte("test"))
		assert.NotEqual(t, scanner.Clean, verdict, "%q", reply)
		if verdict == scanner.Unknown {
			require.Error(t, err, "%q", reply)
			assert.NotErrorIs(t, err, scanner.ErrUnavailable, "it was reached, so the attempt counts")
		}
	}
	verdict, err := scanner.New(fakeDaemon(t, "stream: OK\x00")).Scan(context.Background(), []byte("test"))
	require.NoError(t, err)
	assert.Equal(t, scanner.Clean, verdict)
}

func TestScannerThatDoesNotAnswer(t *testing.T) {
	_, err := scanner.New("127.0.0.1:1").Scan(context.Background(), nil)
	assert.ErrorIs(t, err, scanner.ErrUnavailable)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = scanner.New(fakeDaemon(t, "")).Scan(ctx, []byte("test"))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
}

package files_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/storage"
)

// reply is what is left of a response after its body was read and closed.
type reply struct {
	StatusCode int
	Header     http.Header
	Body       string
}

const webApp = "http://localhost:3000"

func send(t *testing.T, method, url string, body []byte, header http.Header) reply {
	t.Helper()
	request, err := http.NewRequestWithContext(context.Background(), method, url, bytes.NewReader(body))
	require.NoError(t, err)
	if header != nil {
		request.Header = header
	}
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	content, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	return reply{response.StatusCode, response.Header, string(content)}
}

func TestSignedUploadAcceptsOnlyTheAnnouncedFile(t *testing.T) {
	ctx := context.Background()
	api, worker := startStorage(t)
	key := uuid.NewString() + "/" + uuid.NewString()
	url, err := api.SignUpload(ctx, key, 5, time.Minute)
	require.NoError(t, err)

	for name, attempt := range map[string]struct{ method, url, body string }{
		"larger":          {"PUT", url, "hello!"},
		"smaller":         {"PUT", url, "hell"},
		"another file":    {"PUT", strings.Replace(url, key, key+"x", 1), "hello"},
		"another bucket":  {"PUT", strings.Replace(url, "/quarantine/", "/clean/", 1), "hello"},
		"read it back":    {"GET", url, ""},
		"delete it":       {"DELETE", url, ""},
		"no signature":    {"PUT", url[:strings.Index(url, "?")], "hello"},
		"longer validity": {"PUT", strings.Replace(url, "X-Amz-Expires=60", "X-Amz-Expires=6000", 1), "hello"},
	} {
		response := send(t, attempt.method, attempt.url, []byte(attempt.body), nil)
		assert.Equal(t, 403, response.StatusCode, name)
	}
	_, err = worker.ReadUploaded(ctx, key, 100)
	require.ErrorIs(t, err, storage.ErrNotFound)

	response := send(t, "PUT", url, []byte("hello"), http.Header{"Origin": {webApp}, "Content-Type": {"application/pdf"}})
	assert.Equal(t, 200, response.StatusCode)
	assert.Equal(t, webApp, response.Header.Get("Access-Control-Allow-Origin"))
	content, err := worker.ReadUploaded(ctx, key, 100)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(content))
	content, err = worker.ReadUploaded(ctx, key, 3)
	require.NoError(t, err)
	assert.Equal(t, "hel", string(content), "never more than the limit")
	for range 2 {
		require.NoError(t, worker.RemoveUploaded(ctx, key), "removing twice is fine")
	}
	_, err = worker.ReadUploaded(ctx, key, 100)
	assert.ErrorIs(t, err, storage.ErrNotFound)
}

func TestSignedURLsExpire(t *testing.T) {
	ctx := context.Background()
	api, worker := startStorage(t)
	upload, err := api.SignUpload(ctx, uuid.NewString(), 5, time.Second)
	require.NoError(t, err)
	key := uuid.NewString()
	require.NoError(t, worker.Release(ctx, key, []byte("hello"), "application/pdf"))
	download, err := api.SignDownload(ctx, key, "a.pdf", "application/pdf", time.Second)
	require.NoError(t, err)
	time.Sleep(2500 * time.Millisecond)

	response := send(t, "PUT", upload, []byte("hello"), nil)
	assert.Equal(t, 403, response.StatusCode)
	response = send(t, "GET", download, nil, nil)
	assert.Equal(t, 403, response.StatusCode)
}

func TestDownloadsAreSavedAndNeverShown(t *testing.T) {
	ctx := context.Background()
	api, worker := startStorage(t)
	key := uuid.NewString()
	require.NoError(t, worker.Release(ctx, key, []byte("hello"), "application/pdf"))
	for name, disposition := range map[string]string{
		"delivery note.pdf": `attachment; filename="delivery note.pdf"`,
		`a"; x=".pdf`:       `attachment; filename="a\"; x=\".pdf"`,
		"كهرباء.pdf":        `attachment; filename*=utf-8''%D9%83%D9%87%D8%B1%D8%A8%D8%A7%D8%A1.pdf`,
	} {
		url, err := api.SignDownload(ctx, key, name, "application/pdf", time.Minute)
		require.NoError(t, err)

		response := send(t, "GET", url, nil, nil)

		assert.Equal(t, 200, response.StatusCode, name)
		assert.Equal(t, "hello", response.Body)
		assert.Equal(t, disposition, response.Header.Get("Content-Disposition"))
		assert.Equal(t, "application/pdf", response.Header.Get("Content-Type"))
		assert.Equal(t, "private, no-store", response.Header.Get("Cache-Control"))
		changed := send(t, "GET", strings.Replace(url, "attachment", "inline", 1), nil, nil)
		assert.Equal(t, 403, changed.StatusCode, "the name is part of the signature")
	}
}

// Each program's key allows only its own work, whatever happens to the program.
func TestStorageKeysAreLimited(t *testing.T) {
	ctx := context.Background()
	api, worker := startStorage(t)
	key := uuid.NewString()
	require.NoError(t, worker.Release(ctx, key, []byte("hello"), "application/pdf"))

	assert.ErrorContains(t, api.Release(ctx, key, []byte("other"), "application/pdf"), "AccessDenied", "the API cannot release files")
	_, err := api.ReadUploaded(ctx, key, 100)
	assert.ErrorContains(t, err, "AccessDenied", "the API cannot read quarantine")
	url, err := worker.SignDownload(ctx, key, "a.pdf", "application/pdf", time.Minute)
	require.NoError(t, err)
	response := send(t, "GET", url, nil, nil)
	assert.Equal(t, 403, response.StatusCode, "the worker needs no downloads")
}

func TestOnlyTheWebAppMayUploadFromABrowser(t *testing.T) {
	api, _ := startStorage(t)
	url, err := api.SignUpload(context.Background(), uuid.NewString(), 5, time.Minute)
	require.NoError(t, err)
	ask := func(origin string) reply {
		return send(t, "OPTIONS", url, nil, http.Header{
			"Origin": {origin}, "Access-Control-Request-Method": {"PUT"}, "Access-Control-Request-Headers": {"content-type"},
		})
	}
	assert.Equal(t, webApp, ask(webApp).Header.Get("Access-Control-Allow-Origin"))
	assert.Empty(t, ask("https://evil.test").Header.Get("Access-Control-Allow-Origin"))
}

func TestStorageThatIsDown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	down := storage.New(storage.Config{Endpoint: "http://127.0.0.1:1", Region: "x", AccessKey: "x", SecretKey: "x", QuarantineBucket: "q", CleanBucket: "c"})
	_, err := down.ReadUploaded(ctx, "x", 1)
	require.Error(t, err)
	assert.NotErrorIs(t, err, storage.ErrNotFound)
	assert.Error(t, down.Release(ctx, "x", nil, ""))
	assert.Error(t, down.RemoveUploaded(ctx, "x"))
}

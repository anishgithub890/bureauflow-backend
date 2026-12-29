// Package files_test checks uploads, downloads and scans against the real storage service
// and virus scanner, started with the settings in compose.yaml.
package files_test

import (
	"context"
	"encoding/hex"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"bureauflow/internal/platform/scanner"
	"bureauflow/internal/platform/storage"
)

const (
	startTimeout = 90 * time.Second
	apiSecret    = "test-only-api-secret"
	workerSecret = "test-only-worker-secret"
)

// eicar is the harmless text that every virus scanner reports. It is split so that scanners
// do not report this file.
var eicar = `X5O!P%@AP[4\PZX54(P^)7CC)7}` + `$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*`

// setting returns the first group of pattern in compose.yaml.
func setting(t *testing.T, pattern string) string {
	t.Helper()
	compose, err := os.ReadFile("../../compose.yaml")
	require.NoError(t, err)
	found := regexp.MustCompile(pattern).FindSubmatch(compose)
	require.NotNil(t, found, "compose.yaml has no %s", pattern)
	return string(found[1])
}

func run(t *testing.T, request testcontainers.ContainerRequest, port string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	request.ExposedPorts = []string{port}
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{Started: true, ContainerRequest: request})
	require.NoError(t, err) // the reaper removes the container when the test process ends
	if strings.Contains(request.Image, "seaweedfs") {
		require.Eventually(t, func() bool {
			code, _, err := container.Exec(ctx, []string{"sh", "/setup.sh"})
			return err == nil && code == 0
		}, startTimeout, 500*time.Millisecond, "create buckets")
	}
	endpoint, err := container.PortEndpoint(ctx, port, "")
	require.NoError(t, err)
	return endpoint
}

var (
	storageOnce, scannerOnce sync.Once
	storageAddr, scannerAddr string
)

// startStorage returns clients with the keys of the API and of the worker.
func startStorage(t *testing.T) (api, worker *storage.Client) {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker")
	}
	storageOnce.Do(func() {
		keys := setting(t, `(?s)storage-keys:[^\n]*\n    content: \|\n(.*?\n      \]\})`)
		keys = regexp.MustCompile(`\$\{STORAGE_API_SECRET[^}]*\}`).ReplaceAllString(keys, apiSecret)
		keys = regexp.MustCompile(`\$\{STORAGE_WORKER_SECRET[^}]*\}`).ReplaceAllString(keys, workerSecret)
		storageAddr = run(t, testcontainers.ContainerRequest{
			Image: setting(t, `image: (chrislusf/seaweedfs:[^@\s]+)`),
			Cmd:   strings.Fields(setting(t, `(?s)command: >-\n(      server .*?)\n    ports:`)),
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(keys), ContainerFilePath: "/etc/seaweedfs/s3.json", FileMode: 0o644},
				{HostFilePath: "../../infrastructure/docker/storage/create-buckets.sh", ContainerFilePath: "/setup.sh", FileMode: 0o755},
			},
			WaitingFor: wait.ForHTTP("/healthz").WithPort("8333/tcp").WithStartupTimeout(startTimeout),
		}, "8333/tcp")
	})
	require.NotEmpty(t, storageAddr)
	client := func(name, secret string) *storage.Client {
		return storage.New(storage.Config{
			Endpoint: "http://" + storageAddr, Region: "us-east-1", AccessKey: name, SecretKey: secret,
			QuarantineBucket: "quarantine", CleanBucket: "clean",
		})
	}
	return client("api", apiSecret), client("worker", workerSecret)
}

// startScanner runs the real daemon with one signature instead of a million, so that it
// starts at once and needs no downloads.
func startScanner(t *testing.T) *scanner.Client {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker")
	}
	scannerOnce.Do(func() {
		scannerAddr = run(t, testcontainers.ContainerRequest{
			Image: setting(t, `image: (clamav/clamav:[^@\s]+)`),
			Env: map[string]string{
				"CLAMAV_NO_FRESHCLAMD":         "true",
				"CLAMD_CONF_DatabaseDirectory": "/signatures",
				"CLAMD_CONF_AlertEncryptedDoc": setting(t, `CLAMD_CONF_AlertEncryptedDoc: "(\w+)"`),
				"CLAMD_CONF_AlertExceedsMax":   setting(t, `CLAMD_CONF_AlertExceedsMax: "(\w+)"`),
			},
			Files: []testcontainers.ContainerFile{{
				Reader:            strings.NewReader("Test.Virus:0:*:" + hex.EncodeToString([]byte(eicar)) + "\n"),
				ContainerFilePath: "/signatures/test.ndb", FileMode: 0o644,
			}},
			WaitingFor: wait.ForListeningPort("3310/tcp").WithStartupTimeout(startTimeout),
		}, "3310/tcp")
	})
	require.NotEmpty(t, scannerAddr)
	return scanner.New(scannerAddr)
}

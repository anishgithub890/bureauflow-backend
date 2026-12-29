package mail_test

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"bureauflow/internal/platform/mail"
)

const image = "axllent/mailpit:v1.35.1" // keep in step with compose.yaml

func TestSender(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		Started: true,
		ContainerRequest: testcontainers.ContainerRequest{
			Image: image, ExposedPorts: []string{"1025/tcp", "8025/tcp"},
			WaitingFor: wait.ForHTTP("/readyz").WithPort("8025/tcp"),
		},
	})
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)
	host, err := container.Host(ctx)
	require.NoError(t, err)
	smtp, err := container.MappedPort(ctx, "1025/tcp")
	require.NoError(t, err)
	web, err := container.PortEndpoint(ctx, "8025/tcp", "http")
	require.NoError(t, err)
	port, err := strconv.Atoi(smtp.Port())
	require.NoError(t, err)
	cfg := mail.Config{Host: host, Port: port, From: "BureauFlow <no-reply@example.test>", AllowPlaintext: true}
	send := func(cfg mail.Config, to string) error {
		sender, err := mail.NewSender(cfg)
		require.NoError(t, err)
		return sender.Send(ctx, mail.Message{To: to, Subject: "Hello", Text: "https://app.test/#token=a_b-c"})
	}

	require.NoError(t, send(cfg, "guest@example.test"))
	response, err := http.Get(web + "/view/latest.txt")
	require.NoError(t, err)
	defer func() { require.NoError(t, response.Body.Close()) }()
	text, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Contains(t, string(text), "https://app.test/#token=a_b-c")

	assert.Error(t, send(cfg, "a@example.test\r\nBcc: victim@example.test"), "header injection")
	cfg.AllowPlaintext = false
	assert.Error(t, send(cfg, "guest@example.test"), "must not send without encryption by default")
}

package mail_test

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/mail"
)

// rejectingServer speaks just enough SMTP to refuse every recipient.
func rejectingServer(t *testing.T) (port int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reply := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
		reply("220 test")
		for lines := bufio.NewScanner(conn); lines.Scan(); {
			if strings.HasPrefix(lines.Text(), "RCPT") {
				reply("550 no such user " + lines.Text())
				continue
			}
			reply("250 ok")
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

// N09: errors are logged, so they must not name the recipient.
func TestSendErrorsDoNotNameTheRecipient(t *testing.T) {
	sender, err := mail.NewSender(mail.Config{
		Host: "127.0.0.1", Port: rejectingServer(t), From: "no-reply@example.test", AllowPlaintext: true,
	})
	require.NoError(t, err)

	for _, to := range []string{"private.person@example.test", "private.person@@broken"} {
		err := sender.Send(context.Background(), mail.Message{To: to, Subject: "Hello", Text: "Hi"})

		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private.person")
	}
}

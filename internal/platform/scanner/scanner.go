// Package scanner asks a ClamAV daemon whether content is malicious.
//
// The daemon must run with AlertEncryptedDoc and AlertExceedsMax. Without them it reports
// files that it could not look into as clean.
package scanner

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const (
	dialTimeout = 5 * time.Second
	chunkSize   = 64 << 10
	maxReply    = 4 << 10
	// The daemon reports what it could not check under these names.
	uncheckedPrefix = "Heuristics.Encrypted."
	limitsPrefix    = "Heuristics.Limits."
)

// ErrUnavailable means that the daemon could not be reached, which says nothing about the
// content.
var ErrUnavailable = errors.New("virus scanner is not available")

// Verdict is the result of a scan.
type Verdict int

// Verdicts. The zero value is deliberately not Clean.
const (
	Unknown     Verdict = iota
	Clean               // nothing was found
	Malicious           // it contains malware
	Uncheckable         // it needs a password or is too complex to check completely
)

// Client talks to one daemon.
type Client struct{ addr string }

// New returns a Client for host:port. It does not connect yet.
func New(addr string) *Client { return &Client{addr: addr} }

// Scan sends content to the daemon. An error means that there is no verdict.
func (c *Client) Scan(ctx context.Context, content []byte) (Verdict, error) {
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return Unknown, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) }) // ends a blocked read or write
	defer stop()
	reply, err := exchange(conn, content)
	if err = errors.Join(err, conn.Close()); err != nil {
		return Unknown, fmt.Errorf("scan: %w", errors.Join(err, ctx.Err()))
	}
	return parse(reply)
}

// exchange speaks the INSTREAM command: chunks with their length in front, ended by an
// empty one.
func exchange(conn net.Conn, content []byte) (string, error) {
	if _, err := io.WriteString(conn, "zINSTREAM\x00"); err != nil {
		return "", err
	}
	for chunk := range chunks(content) {
		size := binary.BigEndian.AppendUint32(nil, uint32(len(chunk))) //nolint:gosec // at most chunkSize
		if _, err := (&net.Buffers{size, chunk}).WriteTo(conn); err != nil {
			return "", err
		}
	}
	if _, err := conn.Write(make([]byte, 4)); err != nil {
		return "", err
	}
	reply, err := io.ReadAll(io.LimitReader(conn, maxReply))
	return string(bytes.TrimRight(reply, "\x00\n")), err
}

func chunks(content []byte) func(yield func([]byte) bool) {
	return func(yield func([]byte) bool) {
		for len(content) > 0 {
			n := min(len(content), chunkSize)
			if !yield(content[:n]) {
				return
			}
			content = content[n:]
		}
	}
}

// parse accepts only the exact reply for clean content as clean.
func parse(reply string) (Verdict, error) {
	if reply == "stream: OK" {
		return Clean, nil
	}
	name, found := strings.CutSuffix(strings.TrimPrefix(reply, "stream: "), " FOUND")
	switch {
	case !found:
		return Unknown, fmt.Errorf("scan: unexpected reply %q", reply)
	case strings.HasPrefix(name, uncheckedPrefix), strings.HasPrefix(name, limitsPrefix):
		return Uncheckable, nil
	default:
		return Malicious, nil
	}
}

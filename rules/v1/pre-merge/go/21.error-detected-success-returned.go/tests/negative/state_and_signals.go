package shop

import (
	"bytes"
	"io"
	"net"
	"os/exec"
	"strconv"
)

// The error is kept on the struct and returned by Flush; this check only
// stops further work once it is set.
type batch struct {
	err   error
	items []string
}

func (b *batch) Add(item string) {
	if b.err != nil {
		return
	}
	b.items = append(b.items, item)
}

func (b *batch) Flush() error { return b.err }

type encoder struct {
	encodeError error
	buf         []byte
}

func (e *encoder) Bytes() []byte {
	if e.encodeError != nil {
		return nil
	}
	return e.buf
}

// The failure is recorded in state the rest of the function reads.
func pendingCount(load func() (string, error)) int {
	n := 0
	raw, err := load()
	if err != nil {
		n = -1 // the sign-in page reports it
	}
	if v, perr := strconv.Atoi(raw); perr == nil && n == 0 {
		n = v
	}
	return n
}

func runTool(name string) (string, string) {
	var out, stderr bytes.Buffer
	stderrMessage := ""
	cmd := exec.Command(name)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		stderrMessage = stderr.String()
	}
	return out.String(), stderrMessage
}

func healthCheck(ping func() error, record func(string)) error {
	status := "ok"
	if err := ping(); err != nil {
		status = "down"
	}
	record(status)
	return nil
}

// A function with no results cleans up and stops; there is no success to report.
func pipe(client, upstream net.Conn) {
	if _, err := io.Copy(upstream, client); err != nil {
		client.Close()
		upstream.Close()
		return
	}
}

// A bool result already reports the failure.
func isPort(s string) bool {
	if _, err := strconv.Atoi(s); err != nil {
		return false
	}
	return true
}

func lookupPort(s string) (int, bool) {
	p, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return p, true
}

// A fallback that is not a zero value is a deliberate default.
func parsePort(s string, fallback int) int {
	p, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return p
}

// The block cleans up and the error is returned after it.
func copyAll(dst io.WriteCloser, src io.Reader) error {
	_, err := io.Copy(dst, src)
	if err != nil {
		dst.Close()
	}
	return err
}

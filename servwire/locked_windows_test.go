//go:build windows

package servwire

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// body gives data and then err (io.EOF when nil), and tells when it is closed.
type body struct {
	from   io.Reader
	err    error
	closed chan struct{}
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.from.Read(p)
	if err == io.EOF && b.err != nil {
		err = b.err
	}
	return n, err
}

func (b *body) Close() error {
	close(b.closed)
	return nil
}

func (b *body) wait(t *testing.T) {
	t.Helper()
	select {
	case <-b.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("the file was not closed")
	}
}

func fileServer(t *testing.T, size int64, b *body) *Client {
	t.Helper()
	name := serve(t, &Server{Handle: fileHandler(size, b)})
	return NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
}

func lockedRequest() Request {
	at := time.Unix(60, 0)
	return Request{Volume: 7, FileID: strings.Repeat("0a", 16), NotBefore: &at}
}

func TestLockedFileStream(t *testing.T) {
	for _, size := range []int{0, 1, 3*fileBlock + 5} {
		want := bytes.Repeat([]byte{'x', '\n', 0}, size/3+1)[:size]
		b := &body{from: bytes.NewReader(want), closed: make(chan struct{})}
		a, r, err := fileServer(t, int64(size), b).LockedFile(ctx(t), lockedRequest())
		if err != nil {
			t.Fatalf("%d: %v", size, err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, want) || a.File.Size != int64(size) {
			t.Fatalf("%d: got %d bytes, %v", size, len(got), err)
		}
		b.wait(t)
	}
}

func TestLockedFileReadError(t *testing.T) {
	b := &body{from: bytes.NewReader(make([]byte, fileBlock+10)), err: errors.New("bad sector"), closed: make(chan struct{})}
	_, r, err := fileServer(t, 3*fileBlock, b).LockedFile(ctx(t), lockedRequest())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := io.ReadAll(r); !errors.Is(err, ErrShort) || len(got) != fileBlock {
		t.Fatalf("got %d bytes, %v", len(got), err)
	}
	b.wait(t)
}

func TestLockedFileCallerLeaves(t *testing.T) {
	const size = 64 * fileBlock
	b := &body{from: bytes.NewReader(make([]byte, size)), closed: make(chan struct{})}
	c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, r, err := fileServer(t, size, b).LockedFile(c, lockedRequest())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r, make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	r.Close()
	b.wait(t)
}

func TestLockedFileRefused(t *testing.T) {
	name := serve(t, &Server{Handle: fileHandler(-1, nil)})
	c := NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
	a, r, err := c.LockedFile(ctx(t), lockedRequest())
	if !errors.Is(err, ErrRefused) || r != nil || a.Refusal != RefusalNotAllowed {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestLockedFileWrongChecksum(t *testing.T) {
	name := pipeName()
	l, err := ListenForTest(name, selfSID(t))
	if err != nil {
		t.Fatal(err)
	}
	defer closeListener(t, l)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := conn.Read(make([]byte, maxRequest)); err != nil {
			return
		}
		_, _ = conn.Write([]byte(`{"protocol":1,"ok":true,"file":{"size":3}}` + "\nabc" + `{"ok":true,"sha256":"00"}` + "\n"))
	}()
	c := NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
	_, r, err := c.LockedFile(ctx(t), lockedRequest())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := io.ReadAll(r); !errors.Is(err, ErrChecksum) {
		t.Fatalf("%v", err)
	}
}

func fileHandler(size int64, b *body) Handler {
	return func(_ context.Context, _ *Request, _ windows.Token) *Answer {
		if b == nil {
			return Refuse(RefusalNotAllowed)
		}
		return &Answer{OK: true, File: &LockedFile{Size: size}, Body: b}
	}
}

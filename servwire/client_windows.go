//go:build windows

package servwire

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"unsafe"

	"filedo/callstat"

	"golang.org/x/sys/windows"
)

var (
	// ErrUntrustedServer is a pipe whose server is not the service's process.
	// Nothing was sent to it.
	ErrUntrustedServer = errors.New("servwire: the pipe is not served by the " + ServiceName + " service")
	// ErrRefused is an answer that refuses the request.
	ErrRefused = errors.New("servwire: the service refused the request")
	// ErrNoAnswer is a request that was sent and brought no readable answer: a
	// change it asked for may have been made.
	ErrNoAnswer = errors.New("servwire: the request was sent and got no answer")
	// ErrShort is a file that ended before the length the answer named.
	ErrShort = errors.New("servwire: the file ended early")
	// ErrChecksum is a file whose bytes are not the ones the service sent.
	ErrChecksum = errors.New("servwire: the checksum of the file differs")
)

// identity are the machine facts of the server check; the tests replace them.
type identity struct {
	systemOwned func(conn net.Conn) bool // nil: not asked
	pipePID     func(conn net.Conn) (uint32, error)
	servicePID  func() (uint32, error) // 0: not installed or not running
}

// Client asks the service. The zero value is not usable; see NewClient.
type Client struct {
	pipe  string
	facts identity
}

// NewClient returns the client of the installed service.
func NewClient() *Client {
	return &Client{pipe: PipeName, facts: identity{systemOwned: systemOwned, pipePID: pipeServerPID, servicePID: servicePID}}
}

// NewClientAt returns a client of another pipe, with the caller's answer to
// which process the service is; tests of the programs that ask use it.
func NewClientAt(pipe string, servicePID func() (uint32, error)) *Client {
	return &Client{pipe: pipe, facts: identity{pipePID: pipeServerPID, servicePID: servicePID}}
}

// Call sends one request and returns its answer. ctx bounds the whole exchange.
// A refusal returns the answer together with ErrRefused.
func (c *Client) Call(ctx context.Context, req Request) (*Answer, error) {
	req.Protocol = Protocol
	line, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("servwire: request: %w", err)
	}
	// Identification lets the service ask what the caller may list, and no more.
	connected := callstat.Start("service.connect")
	conn, err := dial(ctx, c.pipe)
	if err != nil {
		connected() // a busy pipe that never answered is a wait as well
		return nil, fmt.Errorf("servwire: dial: %w", err)
	}
	defer conn.Close()
	err = c.check(conn)
	connected()
	if err != nil {
		return nil, err
	}
	defer callstat.Start("service.answer")()
	if d, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(d); err != nil {
			return nil, fmt.Errorf("servwire: deadline: %w", err)
		}
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return nil, fmt.Errorf("servwire: send: %w", err)
	}
	data, err := bufio.NewReaderSize(io.LimitReader(conn, maxAnswer), pipeBuffer).ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	a := &Answer{}
	if err := decodeAnswer(data, a); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if a.Protocol != Protocol {
		return nil, fmt.Errorf("servwire: the answer has protocol %d, not %d", a.Protocol, Protocol)
	}
	if !a.OK {
		return a, fmt.Errorf("%w: %s", ErrRefused, a.Refusal)
	}
	return a, nil
}

// LockedFile asks for the contents of one file. The reader gives the bytes and
// returns io.EOF only when all of them came and their checksum is right; it must
// be closed. ctx bounds the whole exchange, the reading too. A refusal returns
// the answer together with ErrRefused and no reader.
func (c *Client) LockedFile(ctx context.Context, req Request) (*Answer, io.ReadCloser, error) {
	req.Protocol, req.Op = Protocol, OpLockedFile
	line, err := json.Marshal(req)
	if err != nil {
		return nil, nil, fmt.Errorf("servwire: request: %w", err)
	}
	connected := callstat.Start("service.connect")
	conn, err := dial(ctx, c.pipe)
	connected()
	if err != nil {
		return nil, nil, fmt.Errorf("servwire: dial: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	closeAll := func() error {
		if !stop() {
			return nil // ctx has closed it
		}
		return conn.Close()
	}
	a, r, err := c.askFile(ctx, conn, line)
	if err != nil {
		closeAll()
		return a, nil, err
	}
	return a, &fileReader{from: r, left: a.File.Size, sum: sha256.New(), close: closeAll}, nil
}

func (c *Client) askFile(ctx context.Context, conn net.Conn, line []byte) (*Answer, *bufio.Reader, error) {
	defer callstat.Start("service.answer")()
	if err := c.check(conn); err != nil {
		return nil, nil, err
	}
	if d, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(d); err != nil {
			return nil, nil, fmt.Errorf("servwire: deadline: %w", err)
		}
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return nil, nil, fmt.Errorf("servwire: send: %w", err)
	}
	r := bufio.NewReaderSize(conn, maxFileLine)
	data, err := r.ReadSlice('\n')
	if err != nil {
		return nil, nil, fmt.Errorf("servwire: answer: %w", err)
	}
	a := &Answer{}
	if err := json.Unmarshal(data, a); err != nil {
		return nil, nil, fmt.Errorf("servwire: answer: %w", err)
	}
	if a.Protocol != Protocol {
		return nil, nil, fmt.Errorf("servwire: the answer has protocol %d, not %d", a.Protocol, Protocol)
	}
	if !a.OK {
		return a, nil, fmt.Errorf("%w: %s", ErrRefused, a.Refusal)
	}
	if a.File == nil || a.File.Size < 0 {
		return nil, nil, errors.New("servwire: the answer names no file")
	}
	return a, r, nil
}

// fileReader reads the announced bytes and then checks the line after them.
type fileReader struct {
	from  *bufio.Reader
	left  int64
	sum   hash.Hash
	end   error // what every further Read returns
	close func() error
}

func (f *fileReader) Read(p []byte) (int, error) {
	if f.end != nil {
		return 0, f.end
	}
	if f.left == 0 {
		f.end = f.trailer()
		return 0, f.end
	}
	if int64(len(p)) > f.left {
		p = p[:f.left]
	}
	n, err := f.from.Read(p)
	f.sum.Write(p[:n])
	f.left -= int64(n)
	if err != nil && f.left > 0 {
		f.end = fmt.Errorf("%w: %d bytes missing: %w", ErrShort, f.left, err)
		return n, f.end
	}
	return n, nil
}

// trailer is io.EOF when the line after the bytes confirms them.
func (f *fileReader) trailer() error {
	data, err := f.from.ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("%w: no checksum line: %w", ErrShort, err)
	}
	var t Trailer
	if err := json.Unmarshal(data, &t); err != nil {
		return fmt.Errorf("%w: %w", ErrChecksum, err)
	}
	if !t.OK {
		return fmt.Errorf("%w: %s", ErrRefused, t.Refusal)
	}
	if t.SHA256 != hex.EncodeToString(f.sum.Sum(nil)) {
		return ErrChecksum
	}
	return io.EOF
}

func (f *fileReader) Close() error {
	f.end = errors.New("servwire: the file is closed")
	return f.close()
}

// check passes only when the pipe's server process is the one the service
// manager runs as the service. A fact that cannot be read fails it.
func (c *Client) check(conn net.Conn) error {
	if c.facts.systemOwned != nil && c.facts.systemOwned(conn) {
		return nil
	}
	pid, err := c.facts.pipePID(conn)
	if err != nil {
		return fmt.Errorf("%w: server process: %w", ErrUntrustedServer, err)
	}
	service, err := c.facts.servicePID()
	if err != nil {
		return fmt.Errorf("%w: service process: %w", ErrUntrustedServer, err)
	}
	if service == 0 || service != pid {
		return ErrUntrustedServer
	}
	return nil
}

func pipeServerPID(conn net.Conn) (uint32, error) {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("the connection exposes no handle")
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(f.Fd()), &pid); err != nil {
		return 0, err
	}
	return pid, nil
}

func servicePID() (uint32, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(m)
	name, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return 0, err
	}
	s, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS_PROCESS
	var need uint32
	if err := windows.QueryServiceStatusEx(s, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&st)), uint32(unsafe.Sizeof(st)), &need); err != nil {
		return 0, err
	}
	return st.ProcessId, nil
}

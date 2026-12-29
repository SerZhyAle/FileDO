//go:build windows

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"filedo/callstat"
	"filedo/fsx"
	"filedo/statedir"

	"golang.org/x/sys/windows"
)

// Framed binary SSH transfer protocol (`filedo _xfer`, FDX1) and client seam.
//
// FDX1 is a private internal FileDO-to-FileDO stdio wire protocol carried over
// `ssh -T -o BatchMode=yes -- <alias> filedo _xfer` with zero user paths on
// the SSH command line, zero listening ports, and key sign-in only.
//
// Wire frame layout (12-byte fixed header, big-endian payload length):
//   bytes 0..3:  "FDX1" magic
//   byte  4:     frame type (uint8)
//   bytes 5..7:  reserved (must be 0, 0, 0)
//   bytes 8..11: payload length (uint32, big-endian)
//   bytes 12..:  payload (UTF-8 JSON for control frames, raw bytes for DATA)

const (
	xferInternalWord        = "_xfer"
	xferProtocolVersion     = 1
	xferFrameHeaderLen      = 12
	maxXferDataChunk        = 1 << 20  // 1 MiB
	maxXferControlPayload   = 16 << 20 // 16 MiB
	defaultXferIOBufferSize = 256 << 10
	defaultXferMaxBadPrefix = 4096

	defaultRemoteXferConnectTimeout = 30 * time.Second
	defaultRemoteXferCloseGrace     = 2 * time.Second
	defaultRemoteXferWaitAfterEOF   = 500 * time.Millisecond
)

var xferFrameMagic = [4]byte{'F', 'D', 'X', '1'}

const (
	xferFrameHello              uint8 = 0x01
	xferFrameHelloOK            uint8 = 0x02
	xferFrameError              uint8 = 0x03
	xferFrameStat               uint8 = 0x10
	xferFrameStatResp           uint8 = 0x11
	xferFrameListTree           uint8 = 0x12
	xferFrameListTreeResp       uint8 = 0x13
	xferFrameMkdir              uint8 = 0x14
	xferFrameMkdirResp          uint8 = 0x15
	xferFramePutInit            uint8 = 0x20
	xferFramePutAck             uint8 = 0x21
	xferFrameData               uint8 = 0x22
	xferFramePutFinish          uint8 = 0x23
	xferFramePutDone            uint8 = 0x24
	xferFrameGetInit            uint8 = 0x30
	xferFrameGetMeta            uint8 = 0x31
	xferFrameGetDone            uint8 = 0x32
	xferFrameDeleteFile         uint8 = 0x40
	xferFrameDeleteFileResp     uint8 = 0x41
	xferFrameRemoveEmptyDir     uint8 = 0x42
	xferFrameRemoveEmptyDirResp uint8 = 0x43
)

// Error kinds returned by remoteXferClientFactory and remoteXferClient.
type remoteXferErrorKind string

const (
	remoteXferErrUnreachable         remoteXferErrorKind = "unreachable"
	remoteXferErrNoFileDO            remoteXferErrorKind = "missing_filedo"
	remoteXferErrNoXfer              remoteXferErrorKind = "missing_xfer"
	remoteXferErrUnsupportedProtocol remoteXferErrorKind = "unsupported_protocol"
	remoteXferErrTransportDrop       remoteXferErrorKind = "transport_drop"
	remoteXferErrCommitAmbiguous     remoteXferErrorKind = "commit_ambiguous"
	remoteXferErrAlreadyExists       remoteXferErrorKind = "already_exists"
	remoteXferErrNotFound            remoteXferErrorKind = "not_found"
	remoteXferErrIsDir               remoteXferErrorKind = "is_dir"
	remoteXferErrNotDir              remoteXferErrorKind = "not_dir"
	remoteXferErrNotEmpty            remoteXferErrorKind = "not_empty"
	remoteXferErrPermissionDenied    remoteXferErrorKind = "permission_denied"
	remoteXferErrChecksumMismatch    remoteXferErrorKind = "checksum_mismatch"
	remoteXferErrSizeMismatch        remoteXferErrorKind = "size_mismatch"
	remoteXferErrInvalidRequest      remoteXferErrorKind = "invalid_request"
	remoteXferErrIO                  remoteXferErrorKind = "io_error"
	remoteXferErrFactoryClosed       remoteXferErrorKind = "factory_closed"
)

type remoteXferError struct {
	Kind    remoteXferErrorKind
	Host    string
	SSH     string
	Version string
	Code    string
	Detail  string
	Message string
	Err     error
}

func (e *remoteXferError) Error() string { return e.Message }
func (e *remoteXferError) Unwrap() error { return e.Err }

func isRemoteXferCommitAmbiguous(err error) bool {
	var re *remoteXferError
	return errors.As(err, &re) && re.Kind == remoteXferErrCommitAmbiguous
}

func isRemoteXferTransportDrop(err error) bool {
	var re *remoteXferError
	return errors.As(err, &re) && (re.Kind == remoteXferErrTransportDrop || re.Kind == remoteXferErrCommitAmbiguous)
}

func isRemoteXferErrorKind(err error, kind remoteXferErrorKind) bool {
	var re *remoteXferError
	return errors.As(err, &re) && re.Kind == kind
}

// --- Protocol payloads ---

type xferHelloReq struct {
	ProtocolVersion int    `json:"protocolVersion"`
	Version         string `json:"version"`
}

type xferHelloOKResp struct {
	ProtocolVersion int    `json:"protocolVersion"`
	Version         string `json:"version"`
	MaxChunkBytes   int    `json:"maxChunkBytes"`
}

type xferErrorResp struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type xferStatReq struct {
	Path string `json:"path"`
}

type xferStatResp struct {
	Path            string `json:"path"`
	Exists          bool   `json:"exists"`
	IsDir           bool   `json:"isDir"`
	IsSymlink       bool   `json:"isSymlink,omitempty"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
}

type xferListTreeReq struct {
	Root string `json:"root"`
}

type xferTreeFile struct {
	RelPath         string `json:"relPath"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
}

type xferTreeDir struct {
	RelPath         string `json:"relPath"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
	Empty           bool   `json:"empty"`
}

type xferTreeUnreadable struct {
	RelPath string `json:"relPath"`
	Error   string `json:"error"`
}

type xferListTreeResp struct {
	Root            string               `json:"root"`
	RootIsDir       bool                 `json:"rootIsDir"`
	RootModUnixNano int64                `json:"rootModUnixNano"`
	Files           []xferTreeFile       `json:"files"`
	Dirs            []xferTreeDir        `json:"dirs"`
	EmptyDirs       []string             `json:"emptyDirs"`
	Unreadable      []xferTreeUnreadable `json:"unreadable"`
}

type xferMkdirReq struct {
	Path            string `json:"path"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano,omitempty"`
}

type xferMkdirResp struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
}

type xferPutInitReq struct {
	Path            string `json:"path"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
	HeadLen         int    `json:"headLen"`
	HeadSHA256      string `json:"headSha256"`
	Replace         bool   `json:"replace"`
	CreateParents   bool   `json:"createParents"`
	Resume          bool   `json:"resume"`
}

type xferPutAckResp struct {
	ResumeOffset int64 `json:"resumeOffset"`
}

type xferPutFinishReq struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type xferPutDoneResp struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	ResumedFrom int64  `json:"resumedFrom"`
}

type xferGetInitReq struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
}

type xferGetMetaResp struct {
	Path            string `json:"path"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
	Offset          int64  `json:"offset"`
	HeadLen         int    `json:"headLen"`
	HeadSHA256      string `json:"headSha256"`
}

type xferGetDoneResp struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type xferDeleteFileReq struct {
	Path string `json:"path"`
}

type xferDeleteFileResp struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted"`
}

type xferRemoveEmptyDirReq struct {
	Path string `json:"path"`
}

type xferRemoveEmptyDirResp struct {
	Path    string `json:"path"`
	Removed bool   `json:"removed"`
}

// xferResumeState mirrors copyResumeState JSON keys so statedir/copy_resume/
// expiry sweeps clean abandoned remote transfer checkpoints automatically.
type xferResumeState struct {
	Schema            string    `json:"schema"`
	Version           int       `json:"version"`
	SourcePath        string    `json:"sourcePath"`
	TargetPath        string    `json:"targetPath"`
	PartialPath       string    `json:"partialPath"`
	SourceSize        int64     `json:"sourceSize"`
	SourceModUnixNano int64     `json:"sourceModUnixNano"`
	HeadSampleLen     int       `json:"headSampleLen"`
	HeadSHA256        string    `json:"headSha256"`
	ConfirmedBytes    int64     `json:"confirmedBytes"`
	ConfirmedSHA256   string    `json:"confirmedSha256,omitempty"`
	TailOffset        int64     `json:"tailOffset"`
	TailLen           int       `json:"tailLen"`
	TailSHA256        string    `json:"tailSha256"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

// --- Framing codec ---

type xferBadMagicError struct {
	Prefix string
}

func (e *xferBadMagicError) Error() string {
	return fmt.Sprintf("unexpected non-FDX1 output: %s", sanitizeRemoteDetail(e.Prefix))
}

func maxPayloadForFrame(frameType uint8) int {
	if frameType == xferFrameData {
		return maxXferDataChunk
	}
	return maxXferControlPayload
}

func writeXferFrame(w io.Writer, frameType uint8, payload []byte) error {
	limit := maxPayloadForFrame(frameType)
	if len(payload) > limit {
		return fmt.Errorf("FDX1 frame 0x%02x payload %d bytes exceeds limit %d", frameType, len(payload), limit)
	}
	var hdr [xferFrameHeaderLen]byte
	copy(hdr[0:4], xferFrameMagic[:])
	hdr[4] = frameType
	// hdr[5:8] remain zero (reserved)
	binary.BigEndian.PutUint32(hdr[8:12], uint32(len(payload)))
	if err := writeAll(w, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if err := writeAll(w, payload); err != nil {
			return err
		}
	}
	return nil
}

func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if n > 0 {
			p = p[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func writeXferJSON(w io.Writer, frameType uint8, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeXferFrame(w, frameType, payload)
}

func writeXferJSONFlush(bw *bufio.Writer, frameType uint8, v any) error {
	if err := writeXferJSON(bw, frameType, v); err != nil {
		return err
	}
	return bw.Flush()
}

func writeXferErrorFlush(bw *bufio.Writer, code, msg string) error {
	return writeXferJSONFlush(bw, xferFrameError, xferErrorResp{Code: code, Message: msg})
}

func readXferFrame(r io.Reader) (uint8, []byte, error) {
	var magic [4]byte
	n, err := io.ReadFull(r, magic[:])
	if err != nil {
		if errors.Is(err, io.EOF) && n == 0 {
			return 0, nil, io.EOF
		}
		if n > 0 && magic[0] != xferFrameMagic[0] {
			return 0, nil, &xferBadMagicError{Prefix: captureNonXferPrefix(r, magic[:n])}
		}
		return 0, nil, err
	}
	if magic != xferFrameMagic {
		return 0, nil, &xferBadMagicError{Prefix: captureNonXferPrefix(r, magic[:])}
	}
	var rest [xferFrameHeaderLen - 4]byte
	if _, err := io.ReadFull(r, rest[:]); err != nil {
		return 0, nil, err
	}
	frameType := rest[0]
	if rest[1] != 0 || rest[2] != 0 || rest[3] != 0 {
		return 0, nil, &xferBadMagicError{Prefix: fmt.Sprintf("FDX1 reserved header bytes non-zero (%d,%d,%d)", rest[1], rest[2], rest[3])}
	}
	payloadLen := binary.BigEndian.Uint32(rest[4:8])
	limit := uint32(maxPayloadForFrame(frameType))
	if payloadLen > limit {
		return 0, nil, fmt.Errorf("FDX1 frame 0x%02x payload %d bytes exceeds limit %d", frameType, payloadLen, limit)
	}
	if payloadLen == 0 {
		return frameType, nil, nil
	}
	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return frameType, payload, nil
}

// captureNonXferPrefix appends already-buffered bytes without blocking so old
// FileDO stdout diagnostics are preserved without hanging an open pipe.
func captureNonXferPrefix(r io.Reader, initial []byte) string {
	buf := make([]byte, 0, len(initial)+256)
	buf = append(buf, initial...)
	if br, ok := r.(*bufio.Reader); ok {
		avail := br.Buffered()
		if avail > 0 {
			want := avail
			maxExtra := defaultXferMaxBadPrefix - len(buf)
			if maxExtra > 0 {
				if want > maxExtra {
					want = maxExtra
				}
				extra := make([]byte, want)
				n, _ := br.Read(extra)
				buf = append(buf, extra[:n]...)
			}
		}
	}
	return string(buf)
}

// --- Entrypoint & server ---

// isXferInternal matches the exact internal SSH transfer helper command line:
// `filedo _xfer`.
func isXferInternal(args []string) bool {
	return len(args) == 2 && args[1] == xferInternalWord
}

// xferInternalMain owns binary stdin and stdout for `filedo _xfer`.
// Logs and any unexpected output go exclusively to stderr.
func xferInternalMain() int {
	signal.Reset(os.Interrupt, syscall.SIGTERM)
	in := os.Stdin
	out := os.Stdout
	os.Stdout = os.Stderr
	if err := runXferServer(in, out); err != nil {
		fmt.Fprintf(os.Stderr, "filedo _xfer: %v\n", err)
		return 1
	}
	return 0
}

func runXferServer(in io.Reader, out io.Writer) error {
	br := bufio.NewReaderSize(in, defaultXferIOBufferSize)
	bw := bufio.NewWriterSize(out, defaultXferIOBufferSize)

	helloDone := false
	for {
		frameType, payload, err := readXferFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if !helloDone {
			if frameType != xferFrameHello {
				_ = writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "expected HELLO frame before any operation")
				continue
			}
			var req xferHelloReq
			if err := json.Unmarshal(payload, &req); err != nil {
				_ = writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), fmt.Sprintf("invalid HELLO payload: %v", err))
				continue
			}
			if req.ProtocolVersion != xferProtocolVersion {
				_ = writeXferErrorFlush(bw, string(remoteXferErrUnsupportedProtocol),
					fmt.Sprintf("unsupported FDX1 protocol version %d (server supports %d)", req.ProtocolVersion, xferProtocolVersion))
				continue
			}
			helloDone = true
			if err := writeXferJSONFlush(bw, xferFrameHelloOK, xferHelloOKResp{
				ProtocolVersion: xferProtocolVersion,
				Version:         version,
				MaxChunkBytes:   maxXferDataChunk,
			}); err != nil {
				return err
			}
			continue
		}

		switch frameType {
		case xferFrameStat:
			if err := handleXferStat(bw, payload); err != nil {
				return err
			}
		case xferFrameListTree:
			if err := handleXferListTree(bw, payload); err != nil {
				return err
			}
		case xferFrameMkdir:
			if err := handleXferMkdir(bw, payload); err != nil {
				return err
			}
		case xferFramePutInit:
			if err := handleXferPut(br, bw, payload); err != nil {
				return err
			}
		case xferFrameGetInit:
			if err := handleXferGet(bw, payload); err != nil {
				return err
			}
		case xferFrameDeleteFile:
			if err := handleXferDeleteFile(bw, payload); err != nil {
				return err
			}
		case xferFrameRemoveEmptyDir:
			if err := handleXferRemoveEmptyDir(bw, payload); err != nil {
				return err
			}
		default:
			if err := writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), fmt.Sprintf("unsupported frame type 0x%02x", frameType)); err != nil {
				return err
			}
		}
	}
}

func xferOSErrorCode(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return string(remoteXferErrNotFound)
	case errors.Is(err, os.ErrExist), errors.Is(err, fsx.ErrDestinationExists):
		return string(remoteXferErrAlreadyExists)
	case errors.Is(err, os.ErrPermission):
		return string(remoteXferErrPermissionDenied)
	default:
		var errno syscall.Errno
		if errors.As(err, &errno) && (errno == errAccessDenied || errno == errWriteProtect) {
			return string(remoteXferErrPermissionDenied)
		}
		return string(remoteXferErrIO)
	}
}

func handleXferStat(bw *bufio.Writer, payload []byte) error {
	var req xferStatReq
	if err := json.Unmarshal(payload, &req); err != nil || req.Path == "" {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "STAT requires a non-empty path")
	}
	info, err := os.Lstat(req.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return writeXferJSONFlush(bw, xferFrameStatResp, xferStatResp{
				Path:   req.Path,
				Exists: false,
			})
		}
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	return writeXferJSONFlush(bw, xferFrameStatResp, xferStatResp{
		Path:            req.Path,
		Exists:          true,
		IsDir:           info.IsDir(),
		IsSymlink:       info.Mode()&os.ModeSymlink != 0,
		Size:            info.Size(),
		ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
	})
}

func handleXferListTree(bw *bufio.Writer, payload []byte) error {
	var req xferListTreeReq
	if err := json.Unmarshal(payload, &req); err != nil || req.Root == "" {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "LIST_TREE requires a non-empty root")
	}
	rootInfo, err := os.Lstat(req.Root)
	if err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	resp := xferListTreeResp{
		Root:            req.Root,
		RootIsDir:       rootInfo.IsDir(),
		RootModUnixNano: fsx.ModTimeOf(rootInfo).UnixNano(),
		Files:           []xferTreeFile{},
		Dirs:            []xferTreeDir{},
		EmptyDirs:       []string{},
		Unreadable:      []xferTreeUnreadable{},
	}
	if !rootInfo.IsDir() {
		resp.Files = append(resp.Files, xferTreeFile{
			RelPath:         "",
			Size:            rootInfo.Size(),
			ModTimeUnixNano: fsx.ModTimeOf(rootInfo).UnixNano(),
		})
		return writeXferJSONFlush(bw, xferFrameListTreeResp, resp)
	}

	type walkItem struct {
		abs string
		rel string
	}
	stack := []walkItem{{abs: req.Root, rel: ""}}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		entries, rerr := os.ReadDir(cur.abs)
		if rerr != nil {
			resp.Unreadable = append(resp.Unreadable, xferTreeUnreadable{
				RelPath: cur.rel,
				Error:   rerr.Error(),
			})
			continue
		}
		if cur.rel != "" && len(entries) == 0 {
			resp.EmptyDirs = append(resp.EmptyDirs, cur.rel)
		}
		for _, entry := range entries {
			name := entry.Name()
			rel := name
			if cur.rel != "" {
				rel = cur.rel + "/" + name
			}
			full := filepath.Join(cur.abs, name)
			entryType := entry.Type()
			if entryType&os.ModeSymlink != 0 {
				continue
			}
			info, ierr := entry.Info()
			if ierr != nil {
				resp.Unreadable = append(resp.Unreadable, xferTreeUnreadable{
					RelPath: rel,
					Error:   ierr.Error(),
				})
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if info.IsDir() {
				subEntries, subErr := os.ReadDir(full)
				isEmpty := false
				if subErr != nil {
					resp.Unreadable = append(resp.Unreadable, xferTreeUnreadable{
						RelPath: rel,
						Error:   subErr.Error(),
					})
				} else {
					isEmpty = len(subEntries) == 0
					if isEmpty {
						resp.EmptyDirs = append(resp.EmptyDirs, rel)
					} else {
						stack = append(stack, walkItem{abs: full, rel: rel})
					}
				}
				resp.Dirs = append(resp.Dirs, xferTreeDir{
					RelPath:         rel,
					ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
					Empty:           isEmpty,
				})
				continue
			}
			if info.Mode().IsRegular() {
				resp.Files = append(resp.Files, xferTreeFile{
					RelPath:         rel,
					Size:            info.Size(),
					ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
				})
			}
		}
	}

	sort.Slice(resp.Files, func(i, j int) bool { return resp.Files[i].RelPath < resp.Files[j].RelPath })
	sort.Slice(resp.Dirs, func(i, j int) bool { return resp.Dirs[i].RelPath < resp.Dirs[j].RelPath })
	sort.Strings(resp.EmptyDirs)
	sort.Slice(resp.Unreadable, func(i, j int) bool { return resp.Unreadable[i].RelPath < resp.Unreadable[j].RelPath })
	return writeXferJSONFlush(bw, xferFrameListTreeResp, resp)
}

func handleXferMkdir(bw *bufio.Writer, payload []byte) error {
	var req xferMkdirReq
	if err := json.Unmarshal(payload, &req); err != nil || req.Path == "" {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "MKDIR requires a non-empty path")
	}
	info, statErr := os.Lstat(req.Path)
	if statErr == nil && !info.IsDir() {
		return writeXferErrorFlush(bw, string(remoteXferErrNotDir), fmt.Sprintf("path exists and is not a directory: %s", req.Path))
	}
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return writeXferErrorFlush(bw, xferOSErrorCode(statErr), statErr.Error())
	}
	created := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(req.Path, 0o755); err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	if req.ModTimeUnixNano != 0 {
		mt := time.Unix(0, req.ModTimeUnixNano)
		if err := fsx.SetFileTimes(req.Path, mt, mt); err != nil {
			return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
		}
	}
	return writeXferJSONFlush(bw, xferFrameMkdirResp, xferMkdirResp{
		Path:    req.Path,
		Created: created,
	})
}

func handleXferDeleteFile(bw *bufio.Writer, payload []byte) error {
	var req xferDeleteFileReq
	if err := json.Unmarshal(payload, &req); err != nil || req.Path == "" {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "DELETE_FILE requires a non-empty path")
	}
	info, err := os.Lstat(req.Path)
	if err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	if info.IsDir() {
		return writeXferErrorFlush(bw, string(remoteXferErrIsDir), fmt.Sprintf("path is a directory: %s", req.Path))
	}
	if err := os.Remove(req.Path); err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	return writeXferJSONFlush(bw, xferFrameDeleteFileResp, xferDeleteFileResp{
		Path:    req.Path,
		Deleted: true,
	})
}

func handleXferRemoveEmptyDir(bw *bufio.Writer, payload []byte) error {
	var req xferRemoveEmptyDirReq
	if err := json.Unmarshal(payload, &req); err != nil || req.Path == "" {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "REMOVE_EMPTY_DIR requires a non-empty path")
	}
	info, err := os.Lstat(req.Path)
	if err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	if !info.IsDir() {
		return writeXferErrorFlush(bw, string(remoteXferErrNotDir), fmt.Sprintf("path is not a directory: %s", req.Path))
	}
	entries, err := os.ReadDir(req.Path)
	if err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	if len(entries) > 0 {
		return writeXferErrorFlush(bw, string(remoteXferErrNotEmpty), fmt.Sprintf("directory is not empty: %s", req.Path))
	}
	if err := os.Remove(req.Path); err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	return writeXferJSONFlush(bw, xferFrameRemoveEmptyDirResp, xferRemoveEmptyDirResp{
		Path:    req.Path,
		Removed: true,
	})
}

// --- Resume sidecar helpers (receiver side) ---

func xferResumeStatePath(dst string) (string, error) {
	dir, err := copyResumeDir()
	if err != nil {
		return "", err
	}
	canonDst := canonicalResumePath(dst)
	sum := sha256.Sum256([]byte("xfer\x00" + strings.ToLower(canonDst)))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json"), nil
}

func loadXferResumeState(statePath string) (xferResumeState, error) {
	var st xferResumeState
	data, err := os.ReadFile(statePath)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	return st, nil
}

func saveXferResumeState(statePath string, st xferResumeState) error {
	if statePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(statePath, data, 0o600)
}

func tryOpenXferResume(
	req xferPutInitReq,
	partialPath string,
	statePath string,
	fullHasher io.Writer,
	resetFullHasher func(),
) (*fsx.PartialFile, xferResumeState, []byte, bool) {
	st, err := loadXferResumeState(statePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			removePartialIfOurs(partialPath)
			removeCopyResumeState(statePath)
		}
		return nil, xferResumeState{}, nil, false
	}

	discard := func() (*fsx.PartialFile, xferResumeState, []byte, bool) {
		resetFullHasher()
		removePartialIfOurs(st.PartialPath)
		removePartialIfOurs(partialPath)
		removeCopyResumeState(statePath)
		return nil, xferResumeState{}, nil, false
	}

	if st.Schema != copyResumeSchema ||
		st.Version != copyResumeVersion ||
		st.UpdatedAt.IsZero() ||
		resumeNow().Sub(st.UpdatedAt) > resumeRetention ||
		st.SourceSize != req.Size ||
		st.SourceModUnixNano != req.ModTimeUnixNano ||
		req.HeadLen <= 0 ||
		st.HeadSampleLen != req.HeadLen ||
		st.HeadSHA256 == "" ||
		!strings.EqualFold(st.HeadSHA256, req.HeadSHA256) ||
		st.ConfirmedBytes <= 0 ||
		st.ConfirmedBytes > req.Size ||
		st.HeadSampleLen <= 0 ||
		st.HeadSampleLen > resumeSampleSize ||
		int64(st.HeadSampleLen) > st.ConfirmedBytes ||
		st.TailLen <= 0 ||
		st.TailLen > resumeSampleSize ||
		st.TailOffset < 0 ||
		st.TailOffset+int64(st.TailLen) != st.ConfirmedBytes {
		return discard()
	}

	pinfo, perr := os.Lstat(partialPath)
	if perr != nil || !pinfo.Mode().IsRegular() || pinfo.Size() < st.ConfirmedBytes {
		return discard()
	}

	f, oerr := os.Open(partialPath)
	if oerr != nil {
		return discard()
	}
	headHasher := sha256.New()
	tailHasher := sha256.New()
	tailRing := make([]byte, 0, st.TailLen)
	headEnd := int64(st.HeadSampleLen)
	tailStart := st.TailOffset
	buf := make([]byte, 64<<10)
	var pos int64
	readErr := error(nil)
	for pos < st.ConfirmedBytes {
		want := int64(len(buf))
		if rem := st.ConfirmedBytes - pos; rem < want {
			want = rem
		}
		n, rerr := f.Read(buf[:want])
		if n > 0 {
			chunk := buf[:n]
			chunkEnd := pos + int64(n)
			_, _ = fullHasher.Write(chunk)
			if pos < headEnd {
				end := headEnd
				if chunkEnd < end {
					end = chunkEnd
				}
				_, _ = headHasher.Write(chunk[:end-pos])
			}
			if chunkEnd > tailStart {
				start := tailStart
				if pos > start {
					start = pos
				}
				slice := chunk[start-pos:]
				_, _ = tailHasher.Write(slice)
				tailRing = append(tailRing, slice...)
			}
			pos = chunkEnd
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) && pos == st.ConfirmedBytes {
				break
			}
			readErr = rerr
			break
		}
	}
	_ = f.Close()
	if readErr != nil || pos != st.ConfirmedBytes {
		return discard()
	}

	headHex := hex.EncodeToString(headHasher.Sum(nil))
	if !strings.EqualFold(headHex, st.HeadSHA256) {
		return discard()
	}
	tailHex := hex.EncodeToString(tailHasher.Sum(nil))
	if !strings.EqualFold(tailHex, st.TailSHA256) {
		return discard()
	}
	if st.ConfirmedSHA256 != "" {
		// Compute prefix SHA-256 without mutating fullHasher state.
		if h, ok := fullHasher.(interface{ Sum([]byte) []byte }); ok {
			prefixHex := hex.EncodeToString(h.Sum(nil))
			if !strings.EqualFold(prefixHex, st.ConfirmedSHA256) {
				return discard()
			}
		}
	}

	pf, resumeErr := fsx.OpenPartialForResume(req.Path, st.ConfirmedBytes)
	if resumeErr != nil {
		return discard()
	}
	return pf, st, tailRing, true
}

func handleXferPut(br *bufio.Reader, bw *bufio.Writer, payload []byte) error {
	var req xferPutInitReq
	if err := json.Unmarshal(payload, &req); err != nil || req.Path == "" || req.Size < 0 {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "PUT_INIT requires non-empty path and non-negative size")
	}
	if req.CreateParents {
		if err := os.MkdirAll(filepath.Dir(req.Path), 0o755); err != nil {
			return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
		}
	}
	if info, err := os.Lstat(req.Path); err == nil {
		if info.IsDir() {
			return writeXferErrorFlush(bw, string(remoteXferErrIsDir), fmt.Sprintf("destination is a directory: %s", req.Path))
		}
		if !req.Replace {
			return writeXferErrorFlush(bw, string(remoteXferErrAlreadyExists), fmt.Sprintf("destination already exists: %s", req.Path))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}

	partialPath := fsx.PartialName(req.Path)
	useResume := req.Resume && req.Size >= resumeMinBytesThreshold()
	fullHasher := sha256.New()
	var (
		pf               *fsx.PartialFile
		state            xferResumeState
		statePath        string
		resumeOffset     int64
		headBuf          []byte
		tailRing         []byte
		lastCheckpointed int64
	)

	if useResume {
		sp, err := xferResumeStatePath(req.Path)
		if err == nil {
			statePath = sp
		}
		if statePath != "" {
			if rpf, rst, rtail, ok := tryOpenXferResume(req, partialPath, statePath, fullHasher, fullHasher.Reset); ok {
				pf = rpf
				state = rst
				tailRing = rtail
				resumeOffset = rst.ConfirmedBytes
				lastCheckpointed = rst.ConfirmedBytes
			}
		}
		if pf == nil {
			removePartialIfOurs(partialPath)
			removeCopyResumeState(statePath)
			fullHasher.Reset()
			state = xferResumeState{
				Schema:            copyResumeSchema,
				Version:           copyResumeVersion,
				SourcePath:        "xfer",
				TargetPath:        canonicalResumePath(req.Path),
				PartialPath:       partialPath,
				SourceSize:        req.Size,
				SourceModUnixNano: req.ModTimeUnixNano,
			}
		}
	}

	if pf == nil {
		var err error
		pf, err = fsx.CreatePartial(req.Path)
		if err != nil {
			return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
		}
	}

	written := resumeOffset
	checkpointBytes := resumeCheckpointBytesThreshold()
	cleanupOnDrop := func() {
		if useResume && lastCheckpointed > 0 {
			_ = pf.CloseKeep()
			return
		}
		pf.Abort()
		removeCopyResumeState(statePath)
	}
	saveCheckpoint := func() error {
		if written <= lastCheckpointed {
			return nil
		}
		if err := callstat.Sync("flush.file", pf.File); err != nil {
			return err
		}
		if state.HeadSHA256 == "" && len(headBuf) > 0 {
			sum := sha256.Sum256(headBuf)
			state.HeadSampleLen = len(headBuf)
			state.HeadSHA256 = hex.EncodeToString(sum[:])
		}
		if len(tailRing) == 0 {
			return nil
		}
		tailSum := sha256.Sum256(tailRing)
		state.TailLen = len(tailRing)
		state.TailOffset = written - int64(len(tailRing))
		state.TailSHA256 = hex.EncodeToString(tailSum[:])
		state.ConfirmedBytes = written
		state.ConfirmedSHA256 = hex.EncodeToString(fullHasher.Sum(nil))
		state.UpdatedAt = resumeNow().UTC()
		if statePath != "" {
			if err := saveXferResumeState(statePath, state); err != nil {
				fmt.Fprintf(os.Stderr, "filedo _xfer: warning: cannot save resume checkpoint: %v\n", err)
				return nil
			}
			lastCheckpointed = written
		}
		return nil
	}

	if err := writeXferJSONFlush(bw, xferFramePutAck, xferPutAckResp{ResumeOffset: resumeOffset}); err != nil {
		cleanupOnDrop()
		return err
	}

	for {
		ft, data, rerr := readXferFrame(br)
		if rerr != nil {
			cleanupOnDrop()
			return rerr
		}
		switch ft {
		case xferFrameData:
			if written+int64(len(data)) > req.Size {
				pf.Abort()
				removeCopyResumeState(statePath)
				return writeXferErrorFlush(bw, string(remoteXferErrSizeMismatch),
					fmt.Sprintf("received more bytes than declared size %d", req.Size))
			}
			if len(data) > 0 {
				if err := writeAll(pf.File, data); err != nil {
					cleanupOnDrop()
					return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
				}
				_, _ = fullHasher.Write(data)
				written += int64(len(data))
				if state.HeadSHA256 == "" && len(headBuf) < resumeSampleSize {
					need := resumeSampleSize - len(headBuf)
					if len(data) < need {
						need = len(data)
					}
					headBuf = append(headBuf, data[:need]...)
				}
				tailRing = appendTailRing(tailRing, data, resumeSampleSize)
				if useResume && written-lastCheckpointed >= checkpointBytes {
					if err := saveCheckpoint(); err != nil {
						cleanupOnDrop()
						return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
					}
				}
			}

		case xferFramePutFinish:
			var finishReq xferPutFinishReq
			if err := json.Unmarshal(data, &finishReq); err != nil {
				pf.Abort()
				removeCopyResumeState(statePath)
				return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), fmt.Sprintf("invalid PUT_FINISH payload: %v", err))
			}
			if written != req.Size || finishReq.Size != req.Size {
				pf.Abort()
				removeCopyResumeState(statePath)
				return writeXferErrorFlush(bw, string(remoteXferErrSizeMismatch),
					fmt.Sprintf("byte count mismatch: received %d, declared %d, finish %d", written, req.Size, finishReq.Size))
			}
			actualSHA := hex.EncodeToString(fullHasher.Sum(nil))
			expectSHA := strings.TrimSpace(finishReq.SHA256)
			if expectSHA == "" || !strings.EqualFold(actualSHA, expectSHA) {
				pf.Abort()
				removeCopyResumeState(statePath)
				return writeXferErrorFlush(bw, string(remoteXferErrChecksumMismatch),
					fmt.Sprintf("SHA-256 mismatch for %s: expected %s, got %s", req.Path, expectSHA, actualSHA))
			}
			// Flush and close BEFORE restoring ModTime and renaming so NTFS
			// dirty-buffer writeback cannot overwrite LastWriteTime.
			if err := callstat.Sync("flush.file", pf.File); err != nil {
				pf.Abort()
				removeCopyResumeState(statePath)
				return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
			}
			actualPartial := pf.PartialPath()
			if err := pf.CloseKeep(); err != nil {
				_ = os.Remove(actualPartial)
				removeCopyResumeState(statePath)
				return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
			}
			if req.ModTimeUnixNano != 0 {
				mt := time.Unix(0, req.ModTimeUnixNano)
				if err := fsx.SetFileTimes(actualPartial, mt, mt); err != nil {
					_ = os.Remove(actualPartial)
					removeCopyResumeState(statePath)
					return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
				}
			}
			var commitErr error
			if req.Replace {
				commitErr = fsx.RenameReplace(actualPartial, req.Path)
			} else {
				commitErr = fsx.RenameNoReplace(actualPartial, req.Path)
			}
			if commitErr != nil {
				_ = os.Remove(actualPartial)
				removeCopyResumeState(statePath)
				return writeXferErrorFlush(bw, xferOSErrorCode(commitErr), commitErr.Error())
			}
			removeCopyResumeState(statePath)
			return writeXferJSONFlush(bw, xferFramePutDone, xferPutDoneResp{
				Path:        req.Path,
				Size:        req.Size,
				SHA256:      actualSHA,
				ResumedFrom: resumeOffset,
			})

		default:
			cleanupOnDrop()
			return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), fmt.Sprintf("unexpected frame 0x%02x during PUT", ft))
		}
	}
}

func appendTailRing(tailRing, chunk []byte, maxLen int) []byte {
	if maxLen <= 0 || len(chunk) == 0 {
		return tailRing
	}
	if len(chunk) >= maxLen {
		if cap(tailRing) < maxLen {
			tailRing = make([]byte, maxLen)
		} else {
			tailRing = tailRing[:maxLen]
		}
		copy(tailRing, chunk[len(chunk)-maxLen:])
		return tailRing
	}
	combined := len(tailRing) + len(chunk)
	if combined <= maxLen {
		return append(tailRing, chunk...)
	}
	drop := combined - maxLen
	copy(tailRing, tailRing[drop:])
	return append(tailRing[:len(tailRing)-drop], chunk...)
}

func handleXferGet(bw *bufio.Writer, payload []byte) error {
	var req xferGetInitReq
	if err := json.Unmarshal(payload, &req); err != nil || req.Path == "" || req.Offset < 0 {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest), "GET_INIT requires non-empty path and non-negative offset")
	}
	f, err := os.Open(req.Path)
	if err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	if info.IsDir() {
		return writeXferErrorFlush(bw, string(remoteXferErrIsDir), fmt.Sprintf("path is a directory: %s", req.Path))
	}
	size := info.Size()
	if req.Offset > size {
		return writeXferErrorFlush(bw, string(remoteXferErrInvalidRequest),
			fmt.Sprintf("offset %d exceeds file size %d", req.Offset, size))
	}

	headLen := int(min(size, int64(resumeSampleSize)))
	headSHA := ""
	if headLen > 0 {
		buf := make([]byte, headLen)
		if _, err := io.ReadFull(f, buf); err != nil {
			return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
		}
		sum := sha256.Sum256(buf)
		headSHA = hex.EncodeToString(sum[:])
	}

	fullHasher := sha256.New()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
	}
	if req.Offset > 0 {
		if _, err := io.CopyN(fullHasher, f, req.Offset); err != nil {
			return writeXferErrorFlush(bw, xferOSErrorCode(err), err.Error())
		}
	}

	if err := writeXferJSONFlush(bw, xferFrameGetMeta, xferGetMetaResp{
		Path:            req.Path,
		Size:            size,
		ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
		Offset:          req.Offset,
		HeadLen:         headLen,
		HeadSHA256:      headSHA,
	}); err != nil {
		return err
	}

	remaining := size - req.Offset
	buf := make([]byte, maxXferDataChunk)
	for remaining > 0 {
		want := int64(len(buf))
		if remaining < want {
			want = remaining
		}
		n, rerr := f.Read(buf[:want])
		if n > 0 {
			chunk := buf[:n]
			_, _ = fullHasher.Write(chunk)
			if err := writeXferFrame(bw, xferFrameData, chunk); err != nil {
				return err
			}
			remaining -= int64(n)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) && remaining == 0 {
				break
			}
			if errors.Is(rerr, io.EOF) {
				return writeXferErrorFlush(bw, string(remoteXferErrSizeMismatch),
					fmt.Sprintf("file shrunk while reading: %d bytes remaining", remaining))
			}
			return writeXferErrorFlush(bw, xferOSErrorCode(rerr), rerr.Error())
		}
	}
	return writeXferJSONFlush(bw, xferFrameGetDone, xferGetDoneResp{
		Size:   size,
		SHA256: hex.EncodeToString(fullHasher.Sum(nil)),
	})
}

// --- Client launcher & test seam ---

func sshXferCommandArgs(host remoteHost) ([]string, error) {
	if err := validateRemoteSSHTarget(host.SSH); err != nil {
		return nil, fmt.Errorf("invalid ssh target for remote computer %q: %w", host.Name, err)
	}
	return []string{"-T", "-o", "BatchMode=yes", "--", host.SSH, "filedo", xferInternalWord}, nil
}

type remoteXferProcess struct {
	stdin        io.WriteCloser
	stdout       io.ReadCloser
	stderr       *remoteStderrTail
	cmd          *exec.Cmd
	inJob        bool
	kill         func() error
	done         <-chan struct{}
	onStdoutDone func()

	mu      sync.Mutex
	waitErr error
	waited  bool
}

func newPipeXferProcess(stdin io.WriteCloser, stdout io.ReadCloser) *remoteXferProcess {
	return &remoteXferProcess{
		stdin:  stdin,
		stdout: stdout,
		stderr: newRemoteStderrTail(remoteMCPErrorTailBytes),
	}
}

func (p *remoteXferProcess) stderrText() string {
	if p == nil || p.stderr == nil {
		return ""
	}
	return p.stderr.String()
}

func (p *remoteXferProcess) getWaitErr() (error, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr, p.waited
}

func (p *remoteXferProcess) setWaitErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waitErr = err
	p.waited = true
}

func (p *remoteXferProcess) killProcess() {
	if p.kill != nil {
		_ = p.kill()
		return
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func startRemoteXferCmd(cmd *exec.Cmd, job *remoteJobObject, suspended bool) (*remoteXferProcess, error) {
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 2 * time.Second
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	tail := newRemoteStderrTail(remoteMCPErrorTailBytes)
	cmd.Stderr = tail

	inJob := false
	if suspended && job != nil {
		if err := job.startSuspended(cmd); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		inJob = true
	} else {
		if err := cmd.Start(); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		if job != nil {
			if err := job.assign(cmd); err != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				_ = stdin.Close()
				_ = stdout.Close()
				return nil, err
			}
			inJob = true
		}
	}

	stdoutDone := make(chan struct{})
	done := make(chan struct{})
	var stdoutOnce sync.Once
	proc := &remoteXferProcess{
		stdin:  stdin,
		stdout: stdout,
		stderr: tail,
		cmd:    cmd,
		inJob:  inJob,
		done:   done,
		onStdoutDone: func() {
			stdoutOnce.Do(func() { close(stdoutDone) })
		},
	}
	go func() {
		<-stdoutDone
		err := cmd.Wait()
		proc.setWaitErr(err)
		close(done)
	}()
	return proc, nil
}

type remoteXferClientFactoryOptions struct {
	Launch         func(ctx context.Context, host remoteHost) (*remoteXferProcess, error)
	VersionProbe   func(ctx context.Context, host remoteHost) string
	ConnectTimeout time.Duration
	CloseGrace     time.Duration
}

type remoteXferClientFactory struct {
	launch         func(ctx context.Context, host remoteHost) (*remoteXferProcess, error)
	versionProbe   func(ctx context.Context, host remoteHost) string
	connectTimeout time.Duration
	closeGrace     time.Duration

	mu     sync.Mutex
	closed bool
	job    *remoteJobObject
}

func newRemoteXferClientFactory(opts remoteXferClientFactoryOptions) *remoteXferClientFactory {
	connect := opts.ConnectTimeout
	if connect <= 0 {
		connect = defaultRemoteXferConnectTimeout
	}
	grace := opts.CloseGrace
	if grace <= 0 {
		grace = defaultRemoteXferCloseGrace
	}
	f := &remoteXferClientFactory{
		connectTimeout: connect,
		closeGrace:     grace,
	}
	if opts.Launch != nil {
		f.launch = opts.Launch
		f.versionProbe = opts.VersionProbe
	} else {
		f.launch = f.launchSSH
		if opts.VersionProbe != nil {
			f.versionProbe = opts.VersionProbe
		} else {
			f.versionProbe = f.probeRemoteVersionSSH
		}
	}
	return f
}

func (f *remoteXferClientFactory) ensureJob() (*remoteJobObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, &remoteXferError{
			Kind:    remoteXferErrFactoryClosed,
			Message: "remote transfer client factory is closed",
		}
	}
	if f.job == nil {
		job, err := newRemoteJobObject()
		if err != nil {
			return nil, err
		}
		f.job = job
	}
	return f.job, nil
}

func (f *remoteXferClientFactory) launchSSH(_ context.Context, host remoteHost) (*remoteXferProcess, error) {
	args, err := sshXferCommandArgs(host)
	if err != nil {
		return nil, err
	}
	job, err := f.ensureJob()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("ssh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW)}
	return startRemoteXferCmd(cmd, job, true)
}

func (f *remoteXferClientFactory) probeRemoteVersionSSH(ctx context.Context, host remoteHost) string {
	args, err := sshVersionProbeArgs(host)
	if err != nil {
		return ""
	}
	job, err := f.ensureJob()
	if err != nil {
		return ""
	}
	probeCtx, cancel := context.WithTimeout(ctx, defaultRemoteMCPVersionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, "ssh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW)}
	cmd.WaitDelay = time.Second
	var out, errBuf remoteStderrTail
	out.max = 1024
	errBuf.max = 1024
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := job.startSuspended(cmd); err != nil {
		return ""
	}
	if err := cmd.Wait(); err != nil {
		return ""
	}
	return parseRemoteVersionLine(out.String())
}

func (f *remoteXferClientFactory) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	job := f.job
	f.job = nil
	f.mu.Unlock()
	if job != nil {
		return job.close()
	}
	return nil
}

func (f *remoteXferClientFactory) Open(ctx context.Context, host remoteHost) (*remoteXferClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	closed := f.closed
	f.mu.Unlock()
	if closed {
		return nil, &remoteXferError{
			Kind:    remoteXferErrFactoryClosed,
			Host:    host.Name,
			SSH:     host.SSH,
			Message: fmt.Sprintf("remote transfer client factory is closed (cannot contact %q)", host.Name),
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, f.connectTimeout)
	defer cancel()

	proc, err := f.launch(dialCtx, host)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, f.classifyLaunchError(dialCtx, host, err, "", "", false)
	}
	if proc.cmd != nil && !proc.inJob {
		job, jerr := f.ensureJob()
		if jerr != nil {
			proc.killProcess()
			if proc.onStdoutDone != nil {
				proc.onStdoutDone()
			}
			_ = proc.stdin.Close()
			_ = proc.stdout.Close()
			return nil, jerr
		}
		if aerr := job.assign(proc.cmd); aerr != nil {
			proc.killProcess()
			if proc.onStdoutDone != nil {
				proc.onStdoutDone()
			}
			_ = proc.stdin.Close()
			_ = proc.stdout.Close()
			return nil, f.classifyLaunchError(dialCtx, host, aerr, proc.stderrText(), "", false)
		}
		proc.inJob = true
	}

	client := &remoteXferClient{
		host:       host,
		proc:       proc,
		br:         bufio.NewReaderSize(proc.stdout, defaultXferIOBufferSize),
		bw:         bufio.NewWriterSize(proc.stdin, defaultXferIOBufferSize),
		closeGrace: f.closeGrace,
		maxChunk:   maxXferDataChunk,
	}

	if err := client.handshake(dialCtx); err != nil {
		var badMagic *xferBadMagicError
		isBadMagic := errors.As(err, &badMagic)
		nonProto := ""
		if isBadMagic {
			nonProto = badMagic.Prefix
		}
		_ = client.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if proc.done != nil {
			select {
			case <-proc.done:
			case <-time.After(defaultRemoteXferWaitAfterEOF):
			}
		}
		waitErr, _ := proc.getWaitErr()
		if waitErr != nil && !isBadMagic {
			err = waitErr
		}
		var re *remoteXferError
		if errors.As(err, &re) && re.Kind == remoteXferErrUnsupportedProtocol {
			return nil, err
		}
		return nil, f.classifyLaunchError(context.Background(), host, err, proc.stderrText(), nonProto, isBadMagic)
	}
	return client, nil
}

func isMissingXferOutput(lower string) bool {
	return strings.Contains(lower, "unknown command") && strings.Contains(lower, xferInternalWord)
}

func (f *remoteXferClientFactory) classifyLaunchError(ctx context.Context, host remoteHost, cause error, stderr, nonProto string, isBadMagic bool) error {
	combined := strings.ToLower(stderr + "\n" + nonProto)
	if cause != nil {
		combined += "\n" + strings.ToLower(cause.Error())
	}
	detail := sanitizeRemoteDetail(firstNonEmpty(stderr, nonProto, errString(cause)))

	missingXfer := isMissingXferOutput(combined)
	if missingXfer || isBadMagic {
		remoteVer := ""
		if f.versionProbe != nil && ctx.Err() == nil {
			remoteVer = f.versionProbe(ctx, host)
		}
		if missingXfer || remoteVer != "" {
			var msg string
			if remoteVer != "" {
				msg = fmt.Sprintf(
					"remote computer %q (ssh %q) runs FileDO %s, which does not support \"filedo _xfer\" (detail: %s). Update FileDO on %q.",
					host.Name, host.SSH, remoteVer, detail, host.Name,
				)
			} else {
				msg = fmt.Sprintf(
					"remote computer %q (ssh %q) has a FileDO version that does not support \"filedo _xfer\" (detail: %s). Update FileDO on %q.",
					host.Name, host.SSH, detail, host.Name,
				)
			}
			return &remoteXferError{
				Kind:    remoteXferErrNoXfer,
				Host:    host.Name,
				SSH:     host.SSH,
				Version: remoteVer,
				Detail:  detail,
				Message: msg,
				Err:     cause,
			}
		}
	}

	if isMissingFileDOOutput(combined) {
		return &remoteXferError{
			Kind:   remoteXferErrNoFileDO,
			Host:   host.Name,
			SSH:    host.SSH,
			Detail: detail,
			Message: fmt.Sprintf(
				"remote computer %q (ssh %q): FileDO is not installed or not on PATH there (detail: %s). Install FileDO on %q and ensure filedo.exe is on PATH for SSH sessions.",
				host.Name, host.SSH, detail, host.Name,
			),
			Err: cause,
		}
	}

	return &remoteXferError{
		Kind:   remoteXferErrUnreachable,
		Host:   host.Name,
		SSH:    host.SSH,
		Detail: detail,
		Message: fmt.Sprintf(
			"remote computer %q (ssh %q) is unreachable: %s. Check SSH reachability and key sign-in (ssh -T -o BatchMode=yes -- %s filedo _xfer).",
			host.Name, host.SSH, detail, host.SSH,
		),
		Err: cause,
	}
}

// --- Client session ---

type remoteXferClient struct {
	host       remoteHost
	proc       *remoteXferProcess
	br         *bufio.Reader
	bw         *bufio.Writer
	closeGrace time.Duration

	version  string
	maxChunk int

	opMu      sync.Mutex
	closeOnce sync.Once
	abortOnce sync.Once
}

func (c *remoteXferClient) Host() remoteHost { return c.host }
func (c *remoteXferClient) Version() string  { return c.version }
func (c *remoteXferClient) MaxChunkBytes() int {
	if c.maxChunk <= 0 || c.maxChunk > maxXferDataChunk {
		return maxXferDataChunk
	}
	return c.maxChunk
}

func (c *remoteXferClient) abortTransport() {
	c.abortOnce.Do(func() {
		c.proc.killProcess()
		if c.proc.stdin != nil {
			_ = c.proc.stdin.Close()
		}
		if c.proc.stdout != nil {
			_ = c.proc.stdout.Close()
		}
		if c.proc.onStdoutDone != nil {
			c.proc.onStdoutDone()
		}
	})
}

func (c *remoteXferClient) Close() error {
	c.closeOnce.Do(func() {
		if c.proc.stdin != nil {
			_ = c.proc.stdin.Close()
		}
		// Close stdout and release cmd.Wait() before waiting for closeGrace:
		// remoteXferClient has no background readLoop to invoke onStdoutDone.
		if c.proc.stdout != nil {
			_ = c.proc.stdout.Close()
		}
		if c.proc.onStdoutDone != nil {
			c.proc.onStdoutDone()
		}
		finished := false
		if c.proc.done != nil && c.closeGrace > 0 {
			select {
			case <-c.proc.done:
				finished = true
			case <-time.After(c.closeGrace):
			}
		}
		if !finished {
			c.proc.killProcess()
			if c.proc.done != nil {
				select {
				case <-c.proc.done:
				case <-time.After(2 * time.Second):
				}
			}
		}
	})
	return nil
}

func (c *remoteXferClient) bindCancel(ctx context.Context) func() {
	if ctx == nil || ctx.Done() == nil {
		return func() {}
	}
	stop := context.AfterFunc(ctx, c.abortTransport)
	return func() { stop() }
}

func (c *remoteXferClient) remoteErrorFromResp(payload []byte) error {
	var er xferErrorResp
	if err := json.Unmarshal(payload, &er); err != nil {
		return &remoteXferError{
			Kind:    remoteXferErrIO,
			Host:    c.host.Name,
			SSH:     c.host.SSH,
			Version: c.version,
			Message: fmt.Sprintf("remote computer %q (ssh %q): invalid error payload: %v", c.host.Name, c.host.SSH, err),
			Err:     err,
		}
	}
	kind := remoteXferErrorKind(er.Code)
	switch kind {
	case remoteXferErrAlreadyExists,
		remoteXferErrNotFound,
		remoteXferErrIsDir,
		remoteXferErrNotDir,
		remoteXferErrNotEmpty,
		remoteXferErrPermissionDenied,
		remoteXferErrChecksumMismatch,
		remoteXferErrSizeMismatch,
		remoteXferErrInvalidRequest,
		remoteXferErrUnsupportedProtocol,
		remoteXferErrIO:
	default:
		kind = remoteXferErrIO
	}
	return &remoteXferError{
		Kind:    kind,
		Host:    c.host.Name,
		SSH:     c.host.SSH,
		Version: c.version,
		Code:    er.Code,
		Detail:  sanitizeRemoteDetail(er.Message),
		Message: fmt.Sprintf("remote computer %q (ssh %q): %s", c.host.Name, c.host.SSH, sanitizeRemoteDetail(er.Message)),
	}
}

func (c *remoteXferClient) transportDropErr(op string, cause error) error {
	detail := sanitizeRemoteDetail(errString(cause))
	return &remoteXferError{
		Kind:    remoteXferErrTransportDrop,
		Host:    c.host.Name,
		SSH:     c.host.SSH,
		Version: c.version,
		Detail:  detail,
		Message: fmt.Sprintf("remote computer %q (ssh %q): connection lost during %s (%s)", c.host.Name, c.host.SSH, op, detail),
		Err:     cause,
	}
}

func (c *remoteXferClient) handshake(ctx context.Context) error {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	unbind := c.bindCancel(ctx)
	defer unbind()

	if err := writeXferJSONFlush(c.bw, xferFrameHello, xferHelloReq{
		ProtocolVersion: xferProtocolVersion,
		Version:         version,
	}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	ft, payload, err := readXferFrame(c.br)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if ft == xferFrameError {
		return c.remoteErrorFromResp(payload)
	}
	if ft != xferFrameHelloOK {
		return fmt.Errorf("unexpected handshake frame 0x%02x", ft)
	}
	var resp xferHelloOKResp
	if err := json.Unmarshal(payload, &resp); err != nil {
		return fmt.Errorf("invalid HELLO_OK response: %w", err)
	}
	if resp.ProtocolVersion != xferProtocolVersion {
		return &remoteXferError{
			Kind:    remoteXferErrUnsupportedProtocol,
			Host:    c.host.Name,
			SSH:     c.host.SSH,
			Version: resp.Version,
			Message: fmt.Sprintf("remote computer %q (ssh %q) speaks FDX1 protocol version %d (expected %d). Update FileDO on %q.",
				c.host.Name, c.host.SSH, resp.ProtocolVersion, xferProtocolVersion, c.host.Name),
		}
	}
	c.version = strings.TrimSpace(resp.Version)
	if resp.MaxChunkBytes > 0 && resp.MaxChunkBytes <= maxXferDataChunk {
		c.maxChunk = resp.MaxChunkBytes
	} else {
		c.maxChunk = maxXferDataChunk
	}
	return nil
}

func (c *remoteXferClient) rpc(ctx context.Context, op string, reqType uint8, req any, respType uint8, resp any) error {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	unbind := c.bindCancel(ctx)
	defer unbind()

	if err := writeXferJSONFlush(c.bw, reqType, req); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.transportDropErr(op, err)
	}
	ft, payload, err := readXferFrame(c.br)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.transportDropErr(op, err)
	}
	if ft == xferFrameError {
		return c.remoteErrorFromResp(payload)
	}
	if ft != respType {
		return c.transportDropErr(op, fmt.Errorf("unexpected response frame 0x%02x (expected 0x%02x)", ft, respType))
	}
	if err := json.Unmarshal(payload, resp); err != nil {
		return c.transportDropErr(op, fmt.Errorf("invalid %s response: %w", op, err))
	}
	return nil
}

func (c *remoteXferClient) Stat(ctx context.Context, path string) (xferStatResp, error) {
	var resp xferStatResp
	err := c.rpc(ctx, "STAT", xferFrameStat, xferStatReq{Path: path}, xferFrameStatResp, &resp)
	return resp, err
}

func (c *remoteXferClient) ListTree(ctx context.Context, root string) (xferListTreeResp, error) {
	var resp xferListTreeResp
	err := c.rpc(ctx, "LIST_TREE", xferFrameListTree, xferListTreeReq{Root: root}, xferFrameListTreeResp, &resp)
	return resp, err
}

func (c *remoteXferClient) Mkdir(ctx context.Context, path string, modTime time.Time) (xferMkdirResp, error) {
	req := xferMkdirReq{Path: path}
	if !modTime.IsZero() {
		req.ModTimeUnixNano = modTime.UnixNano()
	}
	var resp xferMkdirResp
	err := c.rpc(ctx, "MKDIR", xferFrameMkdir, req, xferFrameMkdirResp, &resp)
	return resp, err
}

func (c *remoteXferClient) DeleteFile(ctx context.Context, path string) (xferDeleteFileResp, error) {
	var resp xferDeleteFileResp
	err := c.rpc(ctx, "DELETE_FILE", xferFrameDeleteFile, xferDeleteFileReq{Path: path}, xferFrameDeleteFileResp, &resp)
	return resp, err
}

func (c *remoteXferClient) RemoveEmptyDir(ctx context.Context, path string) (xferRemoveEmptyDirResp, error) {
	var resp xferRemoveEmptyDirResp
	err := c.rpc(ctx, "REMOVE_EMPTY_DIR", xferFrameRemoveEmptyDir, xferRemoveEmptyDirReq{Path: path}, xferFrameRemoveEmptyDirResp, &resp)
	return resp, err
}

func (c *remoteXferClient) PutBegin(ctx context.Context, req xferPutInitReq) (xferPutAckResp, error) {
	var resp xferPutAckResp
	err := c.rpc(ctx, "PUT_INIT", xferFramePutInit, req, xferFramePutAck, &resp)
	return resp, err
}

func (c *remoteXferClient) PutChunk(ctx context.Context, chunk []byte) error {
	if len(chunk) == 0 {
		return nil
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	unbind := c.bindCancel(ctx)
	defer unbind()

	limit := c.MaxChunkBytes()
	for len(chunk) > 0 {
		part := chunk
		if len(part) > limit {
			part = part[:limit]
		}
		if err := writeXferFrame(c.bw, xferFrameData, part); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return c.transportDropErr("PUT_DATA", err)
		}
		chunk = chunk[len(part):]
	}
	if err := c.bw.Flush(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.transportDropErr("PUT_DATA", err)
	}
	return nil
}

// PutFinish sends the final byte count and SHA-256 and awaits atomic commit.
// If the transport drops after PUT_FINISH is sent and before PUT_DONE arrives,
// PutFinish returns remoteXferErrCommitAmbiguous so callers never delete the
// source on an unknown commit outcome.
func (c *remoteXferClient) PutFinish(ctx context.Context, size int64, sha256Hex string) (xferPutDoneResp, error) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	unbind := c.bindCancel(ctx)
	defer unbind()

	var resp xferPutDoneResp
	if err := writeXferJSONFlush(c.bw, xferFramePutFinish, xferPutFinishReq{
		Size:   size,
		SHA256: sha256Hex,
	}); err != nil {
		if ctx.Err() != nil {
			return resp, ctx.Err()
		}
		return resp, c.commitAmbiguousErr(err)
	}
	ft, payload, err := readXferFrame(c.br)
	if err != nil {
		if ctx.Err() != nil {
			return resp, c.commitAmbiguousErr(ctx.Err())
		}
		return resp, c.commitAmbiguousErr(err)
	}
	if ft == xferFrameError {
		return resp, c.remoteErrorFromResp(payload)
	}
	if ft != xferFramePutDone {
		return resp, c.commitAmbiguousErr(fmt.Errorf("unexpected response frame 0x%02x (expected PUT_DONE)", ft))
	}
	if err := json.Unmarshal(payload, &resp); err != nil {
		return resp, c.commitAmbiguousErr(fmt.Errorf("invalid PUT_DONE response: %w", err))
	}
	return resp, nil
}

func (c *remoteXferClient) commitAmbiguousErr(cause error) error {
	detail := sanitizeRemoteDetail(errString(cause))
	return &remoteXferError{
		Kind:    remoteXferErrCommitAmbiguous,
		Host:    c.host.Name,
		SSH:     c.host.SSH,
		Version: c.version,
		Detail:  detail,
		Message: fmt.Sprintf("remote computer %q (ssh %q): connection lost awaiting PUT_DONE (%s); remote commit state is unknown", c.host.Name, c.host.SSH, detail),
		Err:     cause,
	}
}

type xferPutOptions struct {
	Replace       bool
	CreateParents bool
	Resume        bool
	ChunkBytes    int
	OnProgress    func(sentBytes, totalBytes int64)
}

func (c *remoteXferClient) PutFile(ctx context.Context, localPath, remotePath string, opts xferPutOptions) (xferPutDoneResp, error) {
	var done xferPutDoneResp
	f, err := os.Open(localPath)
	if err != nil {
		return done, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return done, err
	}
	if info.IsDir() {
		return done, fmt.Errorf("source is a directory: %s", localPath)
	}
	size := info.Size()
	headLen := int(min(size, int64(resumeSampleSize)))
	headSHA := ""
	if headLen > 0 {
		hbuf := make([]byte, headLen)
		if _, err := io.ReadFull(f, hbuf); err != nil {
			return done, err
		}
		sum := sha256.Sum256(hbuf)
		headSHA = hex.EncodeToString(sum[:])
	}

	ack, err := c.PutBegin(ctx, xferPutInitReq{
		Path:            remotePath,
		Size:            size,
		ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
		HeadLen:         headLen,
		HeadSHA256:      headSHA,
		Replace:         opts.Replace,
		CreateParents:   opts.CreateParents,
		Resume:          opts.Resume,
	})
	if err != nil {
		return done, err
	}
	if ack.ResumeOffset < 0 || ack.ResumeOffset > size {
		return done, c.transportDropErr("PUT_ACK", fmt.Errorf("invalid resumeOffset %d for size %d", ack.ResumeOffset, size))
	}

	fullHasher := sha256.New()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return done, err
	}
	if ack.ResumeOffset > 0 {
		if _, err := io.CopyN(fullHasher, f, ack.ResumeOffset); err != nil {
			return done, err
		}
	}

	chunkSize := opts.ChunkBytes
	if chunkSize <= 0 || chunkSize > c.MaxChunkBytes() {
		chunkSize = c.MaxChunkBytes()
	}
	buf := make([]byte, chunkSize)
	sent := ack.ResumeOffset
	if opts.OnProgress != nil && sent > 0 {
		opts.OnProgress(sent, size)
	}
	remaining := size - ack.ResumeOffset
	for remaining > 0 {
		want := int64(len(buf))
		if remaining < want {
			want = remaining
		}
		n, rerr := f.Read(buf[:want])
		if n > 0 {
			chunk := buf[:n]
			_, _ = fullHasher.Write(chunk)
			if err := c.PutChunk(ctx, chunk); err != nil {
				return done, err
			}
			sent += int64(n)
			remaining -= int64(n)
			if opts.OnProgress != nil {
				opts.OnProgress(sent, size)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) && remaining == 0 {
				break
			}
			return done, rerr
		}
	}
	return c.PutFinish(ctx, size, hex.EncodeToString(fullHasher.Sum(nil)))
}

type remoteXferGetStream struct {
	client *remoteXferClient
	ctx    context.Context
	unbind func()
	done   bool
	result xferGetDoneResp
}

func (c *remoteXferClient) GetOpen(ctx context.Context, path string, offset int64) (xferGetMetaResp, *remoteXferGetStream, error) {
	c.opMu.Lock()
	unbind := c.bindCancel(ctx)

	var meta xferGetMetaResp
	if err := writeXferJSONFlush(c.bw, xferFrameGetInit, xferGetInitReq{
		Path:   path,
		Offset: offset,
	}); err != nil {
		unbind()
		c.opMu.Unlock()
		if ctx.Err() != nil {
			return meta, nil, ctx.Err()
		}
		return meta, nil, c.transportDropErr("GET_INIT", err)
	}
	ft, payload, err := readXferFrame(c.br)
	if err != nil {
		unbind()
		c.opMu.Unlock()
		if ctx.Err() != nil {
			return meta, nil, ctx.Err()
		}
		return meta, nil, c.transportDropErr("GET_INIT", err)
	}
	if ft == xferFrameError {
		unbind()
		c.opMu.Unlock()
		return meta, nil, c.remoteErrorFromResp(payload)
	}
	if ft != xferFrameGetMeta {
		unbind()
		c.opMu.Unlock()
		return meta, nil, c.transportDropErr("GET_INIT", fmt.Errorf("unexpected response frame 0x%02x (expected GET_META)", ft))
	}
	if err := json.Unmarshal(payload, &meta); err != nil {
		unbind()
		c.opMu.Unlock()
		return meta, nil, c.transportDropErr("GET_INIT", fmt.Errorf("invalid GET_META response: %w", err))
	}
	return meta, &remoteXferGetStream{
		client: c,
		ctx:    ctx,
		unbind: unbind,
	}, nil
}

// NextChunk returns the next DATA chunk, or (nil, nil) once GET_DONE has been
// received. Call Done() to retrieve the final size and full-file SHA-256.
func (s *remoteXferGetStream) NextChunk() ([]byte, error) {
	if s.done {
		return nil, nil
	}
	ft, payload, err := readXferFrame(s.client.br)
	if err != nil {
		s.finish()
		if s.ctx != nil && s.ctx.Err() != nil {
			return nil, s.ctx.Err()
		}
		return nil, s.client.transportDropErr("GET_DATA", err)
	}
	switch ft {
	case xferFrameData:
		return payload, nil
	case xferFrameGetDone:
		var doneResp xferGetDoneResp
		if err := json.Unmarshal(payload, &doneResp); err != nil {
			s.finish()
			return nil, s.client.transportDropErr("GET_DONE", fmt.Errorf("invalid GET_DONE response: %w", err))
		}
		s.result = doneResp
		s.finish()
		return nil, nil
	case xferFrameError:
		err := s.client.remoteErrorFromResp(payload)
		s.finish()
		return nil, err
	default:
		s.finish()
		return nil, s.client.transportDropErr("GET_DATA", fmt.Errorf("unexpected frame 0x%02x during GET", ft))
	}
}

func (s *remoteXferGetStream) Done() xferGetDoneResp { return s.result }

func (s *remoteXferGetStream) finish() {
	if s.done {
		return
	}
	s.done = true
	if s.unbind != nil {
		s.unbind()
		s.unbind = nil
	}
	s.client.opMu.Unlock()
}

func (c *remoteXferClient) GetToWriter(
	ctx context.Context,
	remotePath string,
	offset int64,
	w io.Writer,
	onProgress func(receivedBytes, totalBytes int64),
) (xferGetMetaResp, xferGetDoneResp, error) {
	meta, stream, err := c.GetOpen(ctx, remotePath, offset)
	if err != nil {
		return meta, xferGetDoneResp{}, err
	}
	received := meta.Offset
	for {
		chunk, err := stream.NextChunk()
		if err != nil {
			return meta, xferGetDoneResp{}, err
		}
		if chunk == nil {
			break
		}
		if err := writeAll(w, chunk); err != nil {
			stream.client.abortTransport()
			stream.finish()
			return meta, xferGetDoneResp{}, err
		}
		received += int64(len(chunk))
		if onProgress != nil {
			onProgress(received, meta.Size)
		}
	}
	return meta, stream.Done(), nil
}

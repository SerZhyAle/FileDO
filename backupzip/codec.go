package backupzip

import (
	"archive/zip"
	"errors"
	"io"
	"sync"

	"github.com/klauspost/compress/flate"
)

// Deflate of the zip archives (FILEDO-1979): the klauspost package writes the
// same format as compress/flate, inflates about twice as fast and returns the
// same CorruptInputError, so a damaged stream is judged as before.

// newDeflateWriter is the compressor of every entry written.
func newDeflateWriter(out io.Writer, level int) (*flate.Writer, error) {
	return flate.NewWriter(out, level)
}

// registerDeflate makes zw compress with it at level.
func registerDeflate(zw *zip.Writer, level int) {
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return newDeflateWriter(out, level)
	})
}

// OpenReader is zip.OpenReader that inflates with the faster package.
func OpenReader(path string) (*zip.ReadCloser, error) {
	zr, err := zip.OpenReader(path)
	if zr != nil {
		UseInflater(&zr.Reader)
	}
	return zr, err
}

// UseInflater sets the faster inflater on a zip reader made elsewhere.
func UseInflater(zr *zip.Reader) {
	zr.RegisterDecompressor(zip.Deflate, newInflater)
}

var inflaters sync.Pool

func newInflater(r io.Reader) io.ReadCloser {
	fr, ok := inflaters.Get().(io.ReadCloser)
	if ok {
		fr.(flate.Resetter).Reset(r, nil)
	} else {
		fr = flate.NewReader(r)
	}
	return &pooledInflater{fr: fr}
}

// pooledInflater returns its state to the pool on Close, and refuses to read
// afterwards, as the reader of archive/zip does.
type pooledInflater struct {
	mu sync.Mutex
	fr io.ReadCloser
}

func (r *pooledInflater) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fr == nil {
		return 0, errors.New("zip: Read after Close")
	}
	return r.fr.Read(p)
}

func (r *pooledInflater) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fr == nil {
		return nil
	}
	err := r.fr.Close()
	inflaters.Put(r.fr)
	r.fr = nil
	return err
}

package backupzip

import (
	"bytes"
	stdflate "compress/flate"
	"errors"
	"io"
	"math/rand/v2"
	"testing"
)

// The inflater and deflater of codec.go must do what compress/flate does: the
// streams are read by older builds, and a damaged one is refused as before.

func codecSamples() map[string][]byte {
	rng := rand.New(rand.NewPCG(7, 7))
	noise := make([]byte, 70<<10)
	for i := range noise {
		noise[i] = byte(rng.IntN(256))
	}
	var text bytes.Buffer
	for i := 0; text.Len() < 200<<10; i++ {
		text.WriteString("func packSmallBatchParallel(zw *zip.Writer, batch []Entry) error { // ")
		text.WriteByte(byte('a' + i%26))
		text.WriteByte('\n')
	}
	return map[string][]byte{
		"empty": {}, "one": []byte("a"), "short": []byte("hello, hello, hello\n"),
		"zeros": make([]byte, 100<<10), "noise": noise, "text": text.Bytes(),
	}
}

func deflateWith(t *testing.T, w io.WriteCloser, out *bytes.Buffer, data []byte) []byte {
	t.Helper()
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.Clone(out.Bytes())
}

// inflateVerdict is what the callers of this package tell apart.
func inflateVerdict(r io.ReadCloser) (out []byte, corrupt, short, failed bool) {
	out, err := io.ReadAll(io.LimitReader(r, 4<<20))
	r.Close()
	return out, isFlateCorrupt(err), errors.Is(err, io.ErrUnexpectedEOF), err != nil
}

func TestCodecEqualsStandardFlate(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 9))
	mutants, refused := 0, 0
	for name, data := range codecSamples() {
		for _, level := range []int{0, 1, 6, 9} {
			var a, b bytes.Buffer
			nw, err := newDeflateWriter(&a, level)
			if err != nil {
				t.Fatal(err)
			}
			sw, err := stdflate.NewWriter(&b, level)
			if err != nil {
				t.Fatal(err)
			}
			packed := map[string][]byte{"new": deflateWith(t, nw, &a, data), "std": deflateWith(t, sw, &b, data)}
			for by, stream := range packed {
				for reader, r := range map[string]io.ReadCloser{
					"new": newInflater(bytes.NewReader(stream)), "std": stdflate.NewReader(bytes.NewReader(stream)),
				} {
					got, _, _, failed := inflateVerdict(r)
					if failed || !bytes.Equal(got, data) {
						t.Fatalf("%s level %d: packed by %s, read by %s differs", name, level, by, reader)
					}
				}
				rounds := 120
				if len(stream) > 20<<10 {
					rounds = 15
				}
				for range rounds {
					m := bytes.Clone(stream)
					switch at := rng.IntN(len(m)); rng.IntN(4) {
					case 0:
						m[at] ^= 1 << rng.IntN(8)
					case 1:
						m[at] = byte(rng.IntN(256))
					case 2:
						m = m[:at]
					default:
						m = append(m[:at:at], m[min(at+1+rng.IntN(8), len(m)):]...)
					}
					gn, cn, sn, fn := inflateVerdict(newInflater(bytes.NewReader(m)))
					gs, cs, ss, fs := inflateVerdict(stdflate.NewReader(bytes.NewReader(m)))
					mutants++
					if fs {
						refused++
					}
					if fn != fs || cn != cs || sn != ss || !fs && !bytes.Equal(gn, gs) {
						t.Fatalf("%s level %d by %s, %x..: new corrupt=%v short=%v failed=%v, std %v %v %v", name, level, by, m[:min(len(m), 24)], cn, sn, fn, cs, ss, fs)
					}
				}
			}
		}
	}
	t.Logf("%d damaged streams compared, %d refused by both", mutants, refused)
}

func TestInflaterReadAfterClose(t *testing.T) {
	r := newInflater(bytes.NewReader([]byte{3, 0}))
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(make([]byte, 1)); err == nil {
		t.Fatal("read after close succeeded")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

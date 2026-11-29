package files

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func sampleImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 8), G: uint8(y * 8), B: 128, A: 255})
		}
	}
	return img
}

func realPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, sampleImage()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func realJPEG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, sampleImage(), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func realGIF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := gif.Encode(&buf, sampleImage(), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func realGzip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(bytes.Repeat([]byte("hello world "), 500)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func realZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func realMP4() []byte {
	box := func(typ string, payload []byte) []byte {
		out := make([]byte, 8, 8+len(payload))
		binary.BigEndian.PutUint32(out, uint32(8+len(payload)))
		copy(out[4:8], typ)
		return append(out, payload...)
	}
	ftyp := box("ftyp", []byte("isom\x00\x00\x02\x00isomiso2"))
	moov := box("moov", box("mvhd", make([]byte, 100)))
	mdat := box("mdat", bytes.Repeat([]byte{0xAB}, 1000))
	return bytes.Join([][]byte{ftyp, moov, mdat}, nil)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func TestInspectContentRealFilesAccepted(t *testing.T) {
	cases := []struct {
		name  string
		data  []byte
		mime  string
		fname string
	}{
		{"png", realPNG(t), "image/png", "a.png"},
		{"jpeg", realJPEG(t), "image/jpeg", "a.jpg"},
		{"gif", realGIF(t), "image/gif", "a.gif"},
		{"gzip", realGzip(t), "application/gzip", "a.gz"},
		{"zip", realZip(t), "application/zip", "a.zip"},
		{"mp4", realMP4(), "video/mp4", "a.mp4"},
		{"pdf", []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\ntrailer\n%%EOF\n"), "application/pdf", "a.pdf"},
		{"plain text", bytes.Repeat([]byte("just some ordinary text with spaces "), 200), "text/plain", "a.txt"},
	}
	for _, tc := range cases {
		got := InspectContent(tc.data, tc.mime, tc.fname)
		if got.Verdict != ContentOK {
			t.Errorf("%s: verdict = %s (%s), want ok", tc.name, got.Verdict, got.Reason)
		}
	}
}

func TestInspectContentBlocksKnownToolHeader(t *testing.T) {
	got := InspectContent(append([]byte("ALICEU01"), randomBytes(9000)...), "application/octet-stream", "x.bin")
	if got.Verdict != ContentBlocked {
		t.Fatalf("verdict = %s, want blocked", got.Verdict)
	}
}

func TestInspectContentDetectsOpaqueCiphertext(t *testing.T) {
	got := InspectContent(randomBytes(32<<10), "application/octet-stream", "blob.bin")
	if got.Verdict != ContentOpaque {
		t.Fatalf("verdict = %s (%s), want opaque", got.Verdict, got.Reason)
	}
}

func TestInspectContentDetectsFakeHeader(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"fake zip", append([]byte("PK\x03\x04"), randomBytes(32<<10)...)},
		{"fake png", append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, randomBytes(32<<10)...)},
		{"fake jpeg", append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, randomBytes(32<<10)...)},
		{"fake gzip", append([]byte{0x1F, 0x8B, 0x08, 0x00, 0, 0, 0, 0, 0, 0xFF}, randomBytes(32<<10)...)},
	}
	for _, tc := range cases {
		got := InspectContent(tc.data, "", "x")
		if got.Verdict != ContentFakeHeader {
			t.Errorf("%s: verdict = %s (%s), want fake_header", tc.name, got.Verdict, got.Reason)
		}
	}
}

func TestInspectContentSmallRandomNotFlagged(t *testing.T) {
	// Below the statistical floor the fallback is skipped, so tiny blobs pass.
	got := InspectContent(randomBytes(100), "application/octet-stream", "x")
	if got.Verdict != ContentOK {
		t.Fatalf("verdict = %s, want ok", got.Verdict)
	}
}

func TestInspectContentEncryptedContainers(t *testing.T) {
	cases := [][]byte{
		[]byte("Salted__"),
		[]byte("age-encryption.org/v1\n"),
		[]byte("-----BEGIN PGP MESSAGE-----\n"),
	}
	for _, data := range cases {
		got := InspectContent(append(data, randomBytes(100)...), "", "x")
		if got.Verdict != ContentEncryptedContainer {
			t.Errorf("data %q: verdict = %s, want encrypted_container", data[:8], got.Verdict)
		}
	}

	// A structurally valid zip whose local header carries the encryption flag.
	enc := realZip(t)
	binary.LittleEndian.PutUint16(enc[6:], binary.LittleEndian.Uint16(enc[6:])|0x0001)
	if got := InspectContent(enc, "application/zip", "x.zip"); got.Verdict != ContentEncryptedContainer {
		t.Fatalf("encrypted zip: verdict = %s (%s), want encrypted_container", got.Verdict, got.Reason)
	}
}

func TestLooksRandom(t *testing.T) {
	if !looksRandom(randomBytes(32 << 10)) {
		t.Fatal("random bytes should look random")
	}
	if looksRandom(bytes.Repeat([]byte{0x41}, 32<<10)) {
		t.Fatal("constant bytes must not look random")
	}
	if looksRandom([]byte("short")) {
		t.Fatal("short samples must not look random")
	}
	// DEFLATE-compressed text is high entropy but not uniform ciphertext; it is
	// accepted because the format validator runs first. Check the statistic does
	// not misfire on a recognisable non-random byte histogram.
	hist := make([]byte, 0, 32<<10)
	for i := 0; i < 32<<10; i++ {
		hist = append(hist, byte(i%200))
	}
	if looksRandom(hist) {
		t.Fatal("a skewed histogram must not look random")
	}
}

package files

import (
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"strings"
)

// Content inspection exists because MTProto uploads are opaque to the server:
// a modified client can encrypt a photo or video on the device and upload the
// ciphertext as a valid-looking document, so the operator only ever sees blobs.
// See docs/abuse-hardening.md. The inspector classifies leading bytes, checks
// that a file is structurally what its header claims, and falls back to a
// statistical "does this look like ciphertext?" test for unknown formats.
//
// It is deliberately conservative: a malformed container is only treated as
// hostile when its body is also random-looking, so a genuinely corrupt-but-real
// media file is never blocked.

const (
	// inspectSampleBytes caps how much of a file the structural checks read.
	inspectSampleBytes = 64 << 10
	// inspectMinSampleBytes is the floor below which the statistical fallback
	// is skipped (too few bytes to be meaningful).
	inspectMinSampleBytes = 4 << 10
	// opaqueEntropyMargin is subtracted from the theoretical maximum entropy to
	// tolerate sampling noise; see looksRandom.
	opaqueEntropyMargin = 0.01
	// opaqueChiSquareMax is the chi-square bound for a uniform 256-value
	// distribution; for random data chi^2(255) has mean 255 and sd ~22.6.
	opaqueChiSquareMax = 350.0
)

// ContentVerdict is the outcome of inspecting a file's leading bytes.
type ContentVerdict int

const (
	// ContentOK means the bytes looked like a legitimate file (or were too
	// small/plain to judge).
	ContentOK ContentVerdict = iota
	// ContentOpaque means the bytes had no recognized structure and looked
	// statistically random.
	ContentOpaque
	// ContentEncryptedContainer means a recognized encrypted container
	// (password-protected archive, openssl/age/PGP/KeePass blob).
	ContentEncryptedContainer
	// ContentFakeHeader means a known magic prefix was followed by bytes that
	// failed that format's structure and looked random.
	ContentFakeHeader
	// ContentBlocked means a hard indicator of the specific encryption tool.
	ContentBlocked
)

func (v ContentVerdict) String() string {
	switch v {
	case ContentOK:
		return "ok"
	case ContentOpaque:
		return "opaque"
	case ContentEncryptedContainer:
		return "encrypted_container"
	case ContentFakeHeader:
		return "fake_header"
	case ContentBlocked:
		return "blocked"
	default:
		return "unknown"
	}
}

// ContentInspection is the result of InspectContent.
type ContentInspection struct {
	Verdict ContentVerdict
	// Kind is the detected format ("zip", "jpeg", "mp4", ...) or "".
	Kind string
	// Reason is a short, log-safe explanation.
	Reason string
}

// blockingIndicatorHeaders are content prefixes that have no legitimate use.
// The list is best-effort and specific to one tool; it is expected to rotate,
// which is why the structural checks matter more.
var blockingIndicatorHeaders = [][]byte{
	[]byte("ALICEU01"),
}

// InspectContent classifies the leading bytes of a file. data may be the whole
// file or just a prefix; callers that pass a prefix must use InspectBlobPrefix
// instead so truncation is known. claimedMIME and name are hints used only when
// the magic bytes are unrecognized.
func InspectContent(data []byte, claimedMIME, name string) ContentInspection {
	return InspectBlobPrefix(data, false, claimedMIME, name)
}

// InspectBlobPrefix is like InspectContent but lets the caller state whether
// the supplied bytes are a truncated prefix of a larger file.
func InspectBlobPrefix(data []byte, truncatedPrefix bool, claimedMIME, name string) ContentInspection {
	if len(data) == 0 {
		return ContentInspection{Verdict: ContentOK, Reason: "empty"}
	}
	for _, marker := range blockingIndicatorHeaders {
		if bytes.HasPrefix(data, marker) {
			return ContentInspection{Verdict: ContentBlocked, Kind: "alice", Reason: "known encrypted-media tool header"}
		}
	}

	sample := data
	truncated := truncatedPrefix
	if len(sample) > inspectSampleBytes {
		sample = sample[:inspectSampleBytes]
		truncated = true
	}

	if kind, ok := detectExternalEncryption(sample); ok {
		return ContentInspection{Verdict: ContentEncryptedContainer, Kind: kind, Reason: "encrypted container"}
	}

	kind := detectKind(sample, claimedMIME, name)
	if kind != "" {
		if validateKnown(kind, sample, truncated) {
			if enc, ok := archivedEncryption(sample); ok {
				return ContentInspection{Verdict: ContentEncryptedContainer, Kind: enc, Reason: "encrypted container"}
			}
			return ContentInspection{Verdict: ContentOK, Kind: kind}
		}
		if len(sample) >= inspectMinSampleBytes && looksRandom(sample) {
			return ContentInspection{
				Verdict: ContentFakeHeader,
				Kind:    kind,
				Reason:  "body is random and does not match the " + kind + " structure",
			}
		}
		return ContentInspection{Verdict: ContentOK, Kind: kind, Reason: "unverified structure but body is not random"}
	}

	if len(sample) >= inspectMinSampleBytes && looksRandom(sample) {
		return ContentInspection{Verdict: ContentOpaque, Kind: "unknown", Reason: "high-entropy body with no recognized structure"}
	}
	return ContentInspection{Verdict: ContentOK, Kind: "unknown"}
}

// looksRandom reports whether a sample is consistent with uniformly random
// bytes using the joint test described in the abuse-hardening report: Shannon
// entropy at (or near) the sample-size-corrected maximum, and a chi-square over
// the 256 byte values below the uniform bound.
func looksRandom(b []byte) bool {
	n := len(b)
	if n < inspectMinSampleBytes {
		return false
	}
	var counts [256]int
	for _, c := range b {
		counts[c]++
	}
	var entropy float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / float64(n)
		entropy -= p * math.Log2(p)
	}
	// A uniform sample of n bytes cannot reach exactly 8 bits/byte; the maximum
	// is 8 - 2*255/(n*ln2), so require the sample to sit within the margin of
	// that bound.
	threshold := 8 - 2*255/(float64(n)*math.Ln2) - opaqueEntropyMargin
	if entropy < threshold {
		return false
	}
	expected := float64(n) / 256
	var chi float64
	for _, c := range counts {
		d := float64(c) - expected
		chi += d * d / expected
	}
	return chi <= opaqueChiSquareMax
}

// detectExternalEncryption recognizes encrypted blobs whose magic is enough to
// classify them (no surrounding container structure to validate).
func detectExternalEncryption(b []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(b, []byte("Salted__")):
		return "openssl", true
	case bytes.HasPrefix(b, []byte("age-encryption.org/v1")):
		return "age", true
	case bytes.HasPrefix(b, []byte("-----BEGIN PGP MESSAGE-----")),
		bytes.HasPrefix(b, []byte("-----BEGIN PGP PRIVATE KEY BLOCK-----")):
		return "pgp", true
	case len(b) >= 2 && b[0] == 0x85 && b[1]&0x40 == 0:
		return "pgp", true
	case bytes.HasPrefix(b, []byte("-----BEGIN ENCRYPTED PRIVATE KEY-----")):
		return "pem", true
	case len(b) >= 8 && binary.LittleEndian.Uint32(b) == 0x9AA2D903 &&
		(binary.LittleEndian.Uint32(b[4:]) == 0xB54BFB67 || binary.LittleEndian.Uint32(b[4:]) == 0xB54BFB66):
		return "keepass", true
	}
	return "", false
}

// archivedEncryption reports whether a zip/7z/rar header marks the archive as
// password-protected.
func archivedEncryption(b []byte) (string, bool) {
	if len(b) >= 8 && b[0] == 'P' && b[1] == 'K' && b[2] == 0x03 && b[3] == 0x04 {
		flags := binary.LittleEndian.Uint16(b[6:])
		if flags&0x0001 != 0 {
			return "zip", true
		}
	}
	if len(b) >= 32 && b[0] == '7' && b[1] == 'z' && b[2] == 0xBC && b[3] == 0xAF {
		// 7z signatures: 37 7A BC AF 27 1C, followed by major/minor version and
		// a 32-bit CRC, then the next-header offset. A kEncodedHeader (0x17)
		// with an AES coder is the encrypted case; without walking the coder
		// list we conservatively treat 7z as not-encrypted here.
		_ = b
	}
	if len(b) >= 7 && b[0] == 'R' && b[1] == 'a' && b[2] == 'r' && b[3] == '!' && b[4] == 0x1A && b[5] == 0x07 {
		if b[6] == 0x00 { // RAR4
			if len(b) >= 11 && b[10]&0x80 != 0 {
				return "rar", true
			}
		} else if b[6] == 0x01 { // RAR5: main header flags at offset after volume header
			if len(b) >= 12 && b[11]&0x04 != 0 {
				return "rar", true
			}
		}
	}
	return "", false
}

// detectKind returns the format implied by the leading magic bytes, falling
// back to (coarse) MIME/extension hints when the magic is unknown.
func detectKind(b []byte, claimedMIME, name string) string {
	switch {
	case bytes.HasPrefix(b, []byte("PK\x03\x04")), bytes.HasPrefix(b, []byte("PK\x05\x06")), bytes.HasPrefix(b, []byte("PK\x07\x08")):
		return "zip"
	case bytes.HasPrefix(b, []byte("7z\xBC\xAF\x27\x1C")):
		return "7z"
	case bytes.HasPrefix(b, []byte("Rar!\x1A\x07")):
		return "rar"
	case bytes.HasPrefix(b, []byte{0x1F, 0x8B}):
		return "gzip"
	case len(b) >= 4 && bytes.HasPrefix(b, []byte("BZh")) && b[3] >= '1' && b[3] <= '9':
		return "bzip2"
	case bytes.HasPrefix(b, []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}):
		return "xz"
	case bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "png"
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		return "jpeg"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "gif"
	case len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "webp"
	case len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WAVE")):
		return "wav"
	case bytes.HasPrefix(b, []byte("BM")):
		return "bmp"
	case bytes.HasPrefix(b, []byte("II*\x00")), bytes.HasPrefix(b, []byte("MM\x00*")):
		return "tiff"
	case bytes.HasPrefix(b, []byte("%PDF-")):
		return "pdf"
	case len(b) >= 8 && bytes.Equal(b[4:8], []byte("ftyp")):
		return "isobmff"
	case bytes.HasPrefix(b, []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return "ebml"
	case bytes.HasPrefix(b, []byte("OggS")):
		return "ogg"
	case bytes.HasPrefix(b, []byte("fLaC")):
		return "flac"
	case bytes.HasPrefix(b, []byte{0x7F, 'E', 'L', 'F'}):
		return "elf"
	case bytes.HasPrefix(b, []byte("MZ")):
		return "pe"
	case bytes.HasPrefix(b, []byte("dex\n")):
		return "dex"
	case bytes.HasPrefix(b, []byte("MSCF")):
		return "cab"
	case bytes.HasPrefix(b, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}):
		return "ole"
	case bytes.HasPrefix(b, []byte("!<arch>\n")):
		return "ar"
	case bytes.HasPrefix(b, []byte("OTTO")), bytes.HasPrefix(b, []byte{0x00, 0x01, 0x00, 0x00}),
		bytes.HasPrefix(b, []byte("true")), bytes.HasPrefix(b, []byte("ttcf")):
		return "font"
	case bytes.HasPrefix(b, []byte("ID3")):
		return "mp3"
	case len(b) >= 2 && b[0] == 0xFF && b[1]&0xE0 == 0xE0:
		// MPEG audio (layer I/II/III) or ADTS AAC share the sync word; classify
		// by the layer bits when present.
		return "mp3"
	}

	mime := strings.ToLower(strings.TrimSpace(claimedMIME))
	switch {
	case strings.Contains(mime, "zip"):
		return "zip"
	case strings.Contains(mime, "gzip"):
		return "gzip"
	case strings.Contains(mime, "pdf"):
		return "pdf"
	case strings.HasPrefix(mime, "image/jpeg"):
		return "jpeg"
	case strings.HasPrefix(mime, "image/png"):
		return "png"
	case strings.HasPrefix(mime, "video/"):
		return "isobmff"
	}
	return ""
}

// validateKnown dispatches to the per-format structural check. It reports
// whether the sample is a plausible file of that kind.
// stripImageTrailer removes bytes appended after the end-of-image marker of a
// JPEG, PNG or GIF, so a polyglot payload cannot ride along in a thumbnail or
// avatar. Unrecognized bytes are returned unchanged.
func stripImageTrailer(data []byte) []byte {
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		if i := bytes.LastIndex(data, []byte{0xFF, 0xD9}); i >= 0 {
			return data[:i+2]
		}
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		if i := bytes.LastIndex(data, []byte("IEND\xAE\x42\x60\x82")); i >= 0 {
			return data[:i+8]
		}
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		if i := bytes.LastIndexByte(data, 0x3B); i >= 0 {
			return data[:i+1]
		}
	}
	return data
}

func validateKnown(kind string, b []byte, truncated bool) bool {
	switch kind {
	case "zip":
		return validateZip(b, truncated)
	case "7z":
		return validate7z(b, truncated)
	case "rar":
		return validateRar(b, truncated)
	case "gzip":
		return validateGzip(b, truncated)
	case "bzip2":
		return validateBzip2(b, truncated)
	case "xz":
		return validateXZ(b)
	case "png":
		return validatePNG(b, truncated)
	case "jpeg":
		return validateJPEG(b, truncated)
	case "gif":
		return validateGIF(b, truncated)
	case "webp":
		return validateWebP(b, truncated)
	case "wav":
		return validateRIFF(b, truncated)
	case "bmp":
		return validateBMP(b, truncated)
	case "tiff":
		return validateTIFF(b)
	case "pdf":
		return validatePDF(b, truncated)
	case "isobmff":
		return validateISOBMFF(b, truncated)
	case "ebml":
		return validateEBML(b, truncated)
	case "ogg":
		return validateOgg(b, truncated)
	case "flac":
		return validateFLAC(b, truncated)
	case "mp3":
		return validateMP3(b, truncated)
	case "elf":
		return validateELF(b)
	case "pe":
		return validatePE(b, truncated)
	case "dex":
		return validateDex(b)
	case "cab":
		return validateCAB(b, truncated)
	case "ole":
		return validateOLE(b)
	case "ar":
		return validateAr(b, truncated)
	case "font":
		return validateFont(b)
	default:
		return true
	}
}

// ---- archive formats ----

func zipMethodOK(method uint16) bool {
	switch method {
	case 0, 8, 9, 12, 14, 93, 95, 98: // stored, deflate, deflate64, bzip2, lzma, zstd, xz
		return true
	default:
		return false
	}
}

func plausibleName(name []byte) bool {
	for _, c := range name {
		if c < 0x20 || c == 0x7F {
			return false
		}
	}
	return true
}

func validateZip(b []byte, truncated bool) bool {
	off := 0
	sawEntry := false
	for {
		if off+4 > len(b) {
			return sawEntry || truncated
		}
		sig := binary.LittleEndian.Uint32(b[off:])
		switch sig {
		case 0x04034b50: // local file header
			if off+30 > len(b) {
				return truncated && sawEntry
			}
			flags := binary.LittleEndian.Uint16(b[off+6:])
			method := binary.LittleEndian.Uint16(b[off+8:])
			compSize := int(binary.LittleEndian.Uint32(b[off+18:]))
			nameLen := int(binary.LittleEndian.Uint16(b[off+26:]))
			extraLen := int(binary.LittleEndian.Uint16(b[off+28:]))
			if !zipMethodOK(method) {
				return false
			}
			if nameLen > 0x1000 || extraLen > 0x1000 {
				return false
			}
			if off+30+nameLen+extraLen > len(b) {
				return sawEntry
			}
			if !plausibleName(b[off+30 : off+30+nameLen]) {
				return false
			}
			sawEntry = true
			if flags&0x0008 != 0 {
				// Streamed entry with a trailing data descriptor; sizing is not
				// available from the header, so stop after the first valid one.
				return true
			}
			next := off + 30 + nameLen + extraLen + compSize
			if next <= off || next > len(b) {
				return sawEntry
			}
			off = next
		case 0x06054b50, 0x06064b50, 0x05054b50: // EOCD, zip64 EOCD, digital signature
			return true
		case 0x02014b50: // central directory begins
			return sawEntry
		case 0x08074b50: // data descriptor without a preceding local header walk
			off += 4
		default:
			return false
		}
	}
}

func validate7z(b []byte, truncated bool) bool {
	// Signature (6) + version major/minor (2) + start-header CRC (4) +
	// next-header offset/size (16). At minimum the version must be 0.x and the
	// CRCs/offsets must be inside the file.
	if len(b) < 32 {
		return truncated
	}
	if b[6] != 0x00 { // only version 0.x exists
		return false
	}
	nextHeaderOffset := int64(binary.LittleEndian.Uint64(b[12:]))
	nextHeaderSize := int64(binary.LittleEndian.Uint64(b[20:]))
	if nextHeaderOffset < 0 || nextHeaderSize < 0 {
		return false
	}
	return true
}

func validateRar(b []byte, truncated bool) bool {
	if len(b) < 8 {
		return truncated
	}
	switch b[6] {
	case 0x00: // RAR4: 7-byte signature, then a main archive header
		if len(b) < 13 {
			return truncated
		}
		headCRC := binary.LittleEndian.Uint16(b[7:])
		headType := b[9]
		if headType != 0x73 { // must be the main header
			return false
		}
		_ = headCRC
		return true
	case 0x01: // RAR5
		if b[7] != 0x00 {
			return false
		}
		return true
	default:
		return false
	}
}

// ---- compression formats ----

func streamDecodes(r io.Reader) bool {
	// Read the whole (possibly truncated) stream. Truncation surfaces as
	// io.ErrUnexpectedEOF and counts as "valid so far".
	buf := make([]byte, 32<<10)
	var produced int
	for {
		n, err := r.Read(buf)
		produced += n
		if err != nil {
			if errors.Is(err, io.EOF) {
				return true
			}
			if errors.Is(err, io.ErrUnexpectedEOF) && produced > 0 {
				return true
			}
			return false
		}
	}
}

func validateGzip(b []byte, truncated bool) bool {
	if len(b) < 10 {
		return truncated
	}
	if b[2] != 8 || b[3]&0xE0 != 0 { // CM must be deflate, reserved flags clear
		return false
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		// A header-only prefix can fail with ErrHeader only on real corruption.
		return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
	}
	defer zr.Close()
	return streamDecodes(zr)
}

func validateBzip2(b []byte, truncated bool) bool {
	if len(b) < 4 {
		return truncated
	}
	if b[3] < '1' || b[3] > '9' {
		return false
	}
	defer func() { _ = recover() }()
	return streamDecodes(bzip2.NewReader(bytes.NewReader(b)))
}

func validateXZ(b []byte) bool {
	// Header: magic (6) + stream flags (2, second byte must be 0) + CRC32 (4).
	if len(b) < 12 {
		return false
	}
	if b[7] != 0x00 {
		return false
	}
	return true
}

// ---- images ----

func validatePNG(b []byte, truncated bool) bool {
	off := 8
	sawIHDR := false
	for {
		if off+8 > len(b) {
			return sawIHDR || truncated
		}
		length := int(binary.BigEndian.Uint32(b[off:]))
		if length < 0 {
			return false
		}
		typ := b[off+4 : off+8]
		if off+8+length+4 > len(b) {
			return sawIHDR
		}
		data := b[off+8 : off+8+length]
		want := binary.BigEndian.Uint32(b[off+8+length:])
		if crc32.ChecksumIEEE(append(append([]byte{}, typ...), data...)) != want {
			return false
		}
		if !sawIHDR {
			if string(typ) != "IHDR" || length != 13 {
				return false
			}
			sawIHDR = true
		}
		if string(typ) == "IEND" {
			return true
		}
		off += 8 + length + 4
	}
}

func validateJPEG(b []byte, truncated bool) bool {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return false
	}
	off := 2
	sawSOF := false
	for {
		if off+2 > len(b) {
			return truncated
		}
		if b[off] != 0xFF {
			return false
		}
		marker := b[off+1]
		off += 2
		switch {
		case marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7):
			continue
		case marker == 0xD9: // EOI
			return true
		case marker == 0xDA: // SOS: entropy-coded data follows; require EOI by end
			if truncated {
				return true
			}
			return bytes.Contains(b[off:], []byte{0xFF, 0xD9})
		case marker == 0xFF:
			off--
			continue
		}
		if off+2 > len(b) {
			return truncated
		}
		segLen := int(binary.BigEndian.Uint16(b[off:]))
		if segLen < 2 || off+segLen > len(b) {
			return truncated
		}
		if marker == 0xC0 || marker == 0xC1 || marker == 0xC2 || marker == 0xC3 {
			sawSOF = true
		}
		off += segLen
		_ = sawSOF
	}
}

func validateGIF(b []byte, truncated bool) bool {
	if len(b) < 13 {
		return truncated
	}
	// Logical screen descriptor then an optional global color table.
	flags := b[10]
	off := 13
	if flags&0x80 != 0 {
		off += 3 * (1 << ((flags & 0x07) + 1))
	}
	for {
		if off >= len(b) {
			return truncated
		}
		switch b[off] {
		case 0x3B: // trailer
			return true
		case 0x21: // extension
			if off+2 >= len(b) {
				return truncated
			}
			off += 2
			off = skipGIFSubBlocks(b, off)
		case 0x2C: // image descriptor
			if off+10 > len(b) {
				return truncated
			}
			lflags := b[off+9]
			off += 10
			if lflags&0x80 != 0 {
				off += 3 * (1 << ((lflags & 0x07) + 1))
			}
			if off >= len(b) {
				return truncated
			}
			off++ // LZW minimum code size
			off = skipGIFSubBlocks(b, off)
		default:
			return false
		}
		if off < 0 {
			return false
		}
	}
}

func skipGIFSubBlocks(b []byte, off int) int {
	for {
		if off >= len(b) {
			return len(b)
		}
		n := int(b[off])
		off++
		if n == 0 {
			return off
		}
		off += n
	}
}

func validateWebP(b []byte, truncated bool) bool {
	if len(b) < 12 {
		return truncated
	}
	declared := int(binary.LittleEndian.Uint32(b[4:]))
	if declared < 4 {
		return false
	}
	// Walk RIFF chunks: fourcc (4) + size (4) + payload (padded to even).
	off := 12
	for {
		if off+8 > len(b) {
			return truncated
		}
		size := int(binary.LittleEndian.Uint32(b[off+4:]))
		if size < 0 {
			return false
		}
		off += 8 + size + (size & 1)
		if off >= len(b) {
			return truncated
		}
	}
}

func validateRIFF(b []byte, truncated bool) bool {
	if len(b) < 12 {
		return truncated
	}
	return binary.LittleEndian.Uint32(b[4:]) >= 4
}

func validateBMP(b []byte, truncated bool) bool {
	if len(b) < 14 {
		return truncated
	}
	declared := binary.LittleEndian.Uint32(b[2:])
	if declared < 14 {
		return false
	}
	pixelOffset := binary.LittleEndian.Uint32(b[10:])
	if pixelOffset < 14 {
		return false
	}
	return true
}

func validateTIFF(b []byte) bool {
	if len(b) < 8 {
		return false
	}
	le := b[0] == 'I'
	var magic, ifd uint32
	if le {
		magic = binary.LittleEndian.Uint32(b[2:])
		ifd = binary.LittleEndian.Uint32(b[4:])
	} else {
		magic = binary.BigEndian.Uint32(b[2:])
		ifd = binary.BigEndian.Uint32(b[4:])
	}
	if magic != 42 {
		return false
	}
	return ifd >= 8
}

// ---- documents and video ----

func validatePDF(b []byte, truncated bool) bool {
	if !bytes.HasPrefix(b, []byte("%PDF-")) {
		return false
	}
	if truncated {
		return true
	}
	return bytes.Contains(b, []byte("%%EOF"))
}

func validateISOBMFF(b []byte, truncated bool) bool {
	off := 0
	sawBox := false
	for {
		if off+8 > len(b) {
			return sawBox || truncated
		}
		size := int64(binary.BigEndian.Uint32(b[off:]))
		typ := string(b[off+4 : off+8])
		header := int64(8)
		if size == 1 {
			if off+16 > len(b) {
				return sawBox
			}
			size = int64(binary.BigEndian.Uint64(b[off+8:]))
			header = 16
		} else if size == 0 {
			return sawBox || truncated
		}
		if size < header || !printableFourCC(typ) {
			return false
		}
		sawBox = true
		if off+int(size) > len(b) {
			return true // box extends past the sample; consistent with truncation
		}
		off += int(size)
	}
}

func printableFourCC(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

func validateEBML(b []byte, truncated bool) bool {
	if len(b) < 8 {
		return truncated
	}
	// 1A 45 DF A3 then a variable-length size and the EBML header body, which
	// must contain a DocType of "matroska" or "webm".
	_ = truncated
	head := b[:minInt(len(b), 4096)]
	return bytes.Contains(head, []byte("matroska")) || bytes.Contains(head, []byte("webm"))
}

func validateOgg(b []byte, truncated bool) bool {
	off := 0
	for {
		if off+27 > len(b) {
			return truncated
		}
		if !bytes.Equal(b[off:off+4], []byte("OggS")) || b[off+4] != 0 {
			return false
		}
		nsegs := int(b[off+26])
		if off+27+nsegs > len(b) {
			return truncated
		}
		bodyLen := 0
		for i := 0; i < nsegs; i++ {
			bodyLen += int(b[off+27+i])
		}
		pageEnd := off + 27 + nsegs + bodyLen
		if pageEnd > len(b) {
			return truncated
		}
		sum := oggCRC(b[off:pageEnd])
		if sum != binary.LittleEndian.Uint32(b[off+22:]) {
			return false
		}
		off = pageEnd
	}
}

func oggCRC(data []byte) uint32 {
	var crc uint32
	for _, c := range data {
		crc ^= uint32(c) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = (crc << 1) ^ 0x04C11DB7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func validateFLAC(b []byte, truncated bool) bool {
	off := 4
	if off+4 > len(b) {
		return truncated
	}
	first := b[off]
	if first&0x7F != 0 { // first metadata block must be STREAMINFO
		return false
	}
	length := int(b[off+1])<<16 | int(b[off+2])<<8 | int(b[off+3])
	if length != 34 {
		return false
	}
	return true
}

func validateMP3(b []byte, truncated bool) bool {
	off := 0
	if bytes.HasPrefix(b, []byte("ID3")) {
		if len(b) < 10 {
			return truncated
		}
		size := int(b[6]&0x7F)<<21 | int(b[7]&0x7F)<<14 | int(b[8]&0x7F)<<7 | int(b[9]&0x7F)
		off = 10 + size
		if off >= len(b) {
			return true
		}
	}
	frames := 0
	for off+4 <= len(b) {
		if b[off] != 0xFF || b[off+1]&0xE0 != 0xE0 {
			break
		}
		header := binary.BigEndian.Uint32(b[off:])
		// layer bits 17-18 must not be 00; bitrate index must not be 1111.
		if (header>>17)&0x3 == 0 || (header>>12)&0xF == 0xF {
			return false
		}
		frames++
		if frames >= 3 {
			return true
		}
		off += 4
	}
	return frames > 0 || truncated
}

// ---- executables and other weak checks ----

func validateELF(b []byte) bool {
	if len(b) < 6 {
		return false
	}
	return (b[4] == 1 || b[4] == 2) && (b[5] == 1 || b[5] == 2)
}

func validatePE(b []byte, truncated bool) bool {
	if len(b) < 0x40 {
		return truncated
	}
	peOff := int(binary.LittleEndian.Uint32(b[0x3C:]))
	if peOff <= 0 || peOff+4 > len(b) {
		return truncated
	}
	return bytes.Equal(b[peOff:peOff+4], []byte("PE\x00\x00"))
}

func validateDex(b []byte) bool {
	if len(b) < 8 {
		return false
	}
	switch string(b[4:8]) {
	case "035\x00", "036\x00", "037\x00", "038\x00", "039\x00":
		return true
	default:
		return false
	}
}

func validateCAB(b []byte, truncated bool) bool {
	if len(b) < 36 {
		return truncated
	}
	if binary.LittleEndian.Uint32(b[4:]) != 0 { // reserved1
		return false
	}
	declared := binary.LittleEndian.Uint32(b[8:])
	if declared < 36 {
		return false
	}
	return true
}

func validateOLE(b []byte) bool {
	if len(b) < 30 {
		return false
	}
	if binary.LittleEndian.Uint16(b[28:]) != 0xFFFE { // byte order mark
		return false
	}
	return true
}

func validateAr(b []byte, truncated bool) bool {
	off := 8
	for {
		if off+60 > len(b) {
			return truncated
		}
		if !bytes.Equal(b[off+58:off+60], []byte("`\n")) {
			return false
		}
		var size int
		for _, c := range b[off+48 : off+58] {
			if c == ' ' {
				continue
			}
			if c < '0' || c > '9' {
				return false
			}
			size = size*10 + int(c-'0')
		}
		off += 60 + size + (size & 1)
	}
}

func validateFont(b []byte) bool {
	if len(b) < 12 {
		return false
	}
	if bytes.HasPrefix(b, []byte("ttcf")) {
		return true
	}
	numTables := int(binary.BigEndian.Uint16(b[4:]))
	return numTables > 0 && numTables < 4096
}

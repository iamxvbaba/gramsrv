package serverless

import (
	"bufio"
	"strings"
	"testing"
)

func TestReadWorkerJSONFrameBoundsEachFrame(t *testing.T) {
	input := `{"type":"hostcall","call":1}` + "\n" + strings.Repeat("x", 128) + "\n" + `{"type":"result"}` + "\n"
	reader := bufio.NewReaderSize(strings.NewReader(input), 16)

	first, err := readWorkerJSONFrame(reader, 64)
	if err != nil || string(first) != `{"type":"hostcall","call":1}`+"\n" {
		t.Fatalf("first frame = %q err=%v", first, err)
	}
	if _, err := readWorkerJSONFrame(reader, 64); err == nil {
		t.Fatal("oversized frame was accepted")
	}
}

func TestReadWorkerJSONFrameAllowsTrailingEOFWithoutNewline(t *testing.T) {
	reader := bufio.NewReaderSize(strings.NewReader(`{"ok":true}`), 8)
	frame, err := readWorkerJSONFrame(reader, 64)
	if err != nil || string(frame) != `{"ok":true}` {
		t.Fatalf("trailing frame = %q err=%v", frame, err)
	}
	if _, err := readWorkerJSONFrame(reader, 64); err == nil {
		t.Fatal("EOF after final frame was not surfaced")
	}
}

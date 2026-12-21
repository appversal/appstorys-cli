package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

type seg struct {
	name  string
	flags uint32
}

const (
	segCmdSize = 72
	sigCmdSize = 16
)

// macho builds a minimal but structurally valid 64-bit little-endian Mach-O:
// the given LC_SEGMENT_64 commands (no sections) and, optionally, an
// LC_CODE_SIGNATURE.
func macho(segs []seg, codeSigned bool) []byte {
	const lcCodeSignature = 0x1d

	ncmds := len(segs)
	sizeofcmds := ncmds * segCmdSize
	if codeSigned {
		ncmds++
		sizeofcmds += sigCmdSize
	}

	out := make([]byte, 0, 32+sizeofcmds)
	hdr := make([]byte, 32)
	binary.LittleEndian.PutUint32(hdr[0:], 0xfeedfacf)
	binary.LittleEndian.PutUint32(hdr[4:], 0x01000007) // CPU_TYPE_X86_64
	binary.LittleEndian.PutUint32(hdr[8:], 3)
	binary.LittleEndian.PutUint32(hdr[12:], 2) // MH_EXECUTE
	binary.LittleEndian.PutUint32(hdr[16:], uint32(ncmds))
	binary.LittleEndian.PutUint32(hdr[20:], uint32(sizeofcmds))
	binary.LittleEndian.PutUint32(hdr[24:], 0x200085)
	out = append(out, hdr...)

	for _, s := range segs {
		cmd := make([]byte, segCmdSize)
		binary.LittleEndian.PutUint32(cmd[0:], lcSegment64)
		binary.LittleEndian.PutUint32(cmd[4:], segCmdSize)
		copy(cmd[8:], s.name)
		binary.LittleEndian.PutUint32(cmd[56:], 3) // maxprot rw-
		binary.LittleEndian.PutUint32(cmd[60:], 3) // initprot rw-
		binary.LittleEndian.PutUint32(cmd[64:], 0) // nsects
		binary.LittleEndian.PutUint32(cmd[68:], s.flags)
		out = append(out, cmd...)
	}

	if codeSigned {
		cmd := make([]byte, sigCmdSize)
		binary.LittleEndian.PutUint32(cmd[0:], lcCodeSignature)
		binary.LittleEndian.PutUint32(cmd[4:], sigCmdSize)
		out = append(out, cmd...)
	}
	return out
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "appstorys-cli")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestAcceptsBothShippedShapes is the regression test for BE-246: the darwin
// binaries as they are built and shipped — __DATA_CONST marked read-only, with
// the darwin/amd64 shape (five read-only sections, no code signature) and the
// darwin/arm64 shape (an ad-hoc signature) — must pass.
func TestAcceptsBothShippedShapes(t *testing.T) {
	for name, data := range map[string][]byte{
		"darwin/amd64": macho([]seg{{"__TEXT", 0}, {"__DATA_CONST", sgReadOnly}, {"__DATA", 0}}, false),
		"darwin/arm64": macho([]seg{{"__TEXT", 0}, {"__DATA_CONST", sgReadOnly}, {"__DATA", 0}}, true),
	} {
		if err := check(writeTemp(t, data)); err != nil {
			t.Fatalf("%s: check failed: %v", name, err)
		}
	}
}

// TestRejectsTheBrokenReleaseShape is the defect this check exists for: the
// darwin/amd64 binary shipped in 0.2.0/0.3.0 had __DATA_CONST with flags 0,
// and dyld aborted it on Intel Macs.
func TestRejectsTheBrokenReleaseShape(t *testing.T) {
	path := writeTemp(t, macho([]seg{{"__TEXT", 0}, {"__DATA_CONST", 0}, {"__DATA", 0}}, false))

	err := check(path)
	if err == nil {
		t.Fatal("check accepted a Mach-O whose __DATA_CONST is not read-only")
	}
	if !bytes.Contains([]byte(err.Error()), []byte("SG_READ_ONLY")) {
		t.Fatalf("error does not name the missing flag: %v", err)
	}
}

func TestRejectsAMachOWithoutTheSegment(t *testing.T) {
	// A linker that stops emitting __DATA_CONST changes what we ship, so the
	// check fails loudly instead of passing vacuously.
	path := writeTemp(t, macho([]seg{{"__TEXT", 0}, {"__DATA", 0}}, false))

	err := check(path)
	if err == nil {
		t.Fatal("check accepted a Mach-O with no __DATA_CONST segment")
	}
}

func TestSkipsNonMachOFiles(t *testing.T) {
	// The linux and windows targets: the hook runs on every build target, so
	// these must be a silent no-op.
	for name, data := range map[string][]byte{
		"elf":     {0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"garbage": bytes.Repeat([]byte{0xab}, 64),
		"empty":   {},
	} {
		if err := check(writeTemp(t, data)); err != nil {
			t.Fatalf("%s: check failed: %v", name, err)
		}
	}
}

func TestMalformedLoadCommandsDoNotPanic(t *testing.T) {
	data := macho([]seg{{"__DATA_CONST", sgReadOnly}}, false)
	binary.LittleEndian.PutUint32(data[36:], 1<<20) // cmdsize of the first command
	if err := check(writeTemp(t, data)); err == nil {
		t.Fatal("expected an error for an oversized load command")
	}
}

func TestMissingFileIsAnError(t *testing.T) {
	if err := check(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}

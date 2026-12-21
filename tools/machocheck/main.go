// Command machocheck verifies that a Mach-O executable can be loaded by
// current macOS dyld.
//
// dyld refuses a non-static image whose __DATA_CONST segment is not marked
// read-only — "dyld: __DATA_CONST segment missing SG_READ_ONLY flag" — and
// aborts the process before main runs. The flag lives in the binary's load
// commands, so it is invisible to `go build` and `go test`: only the shipped
// artifact can be checked. The release pipeline runs this on every build
// target.
//
// Why it can be missing: this project needs cgo (tree-sitter), and cgo forces
// external linking, so the Mach-O is produced by the cross toolchain's linker
// rather than by Go's own linker (which sets the flag itself). The cctools
// ld64 in goreleaser-cross marks __DATA_CONST read-only for arm64 only, so the
// darwin/amd64 release shipped without it and aborted at launch on Intel Macs
// (BE-246) — the darwin targets therefore link with LLVM's ld64.lld, which
// sets the flag for both architectures. See the ldflags and the post hook in
// .goreleaser.yaml.
//
// Usage:
//
//	machocheck <file>...
//
// Files that are not 64-bit little-endian Mach-O (the linux and windows build
// targets) are skipped, so it is safe to run against every target.
//
// Exit status: 0 when every Mach-O is loadable; 1 when one is not, when a
// Mach-O has no __DATA_CONST segment at all (the layout changed under us and
// this check can no longer confirm anything), or when a file cannot be parsed.
package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	machMagic64LE = 0xfeedfacf

	lcSegment64        = 0x19
	sgReadOnly  uint32 = 0x10

	// Offsets into an LC_SEGMENT_64 command.
	segNameOff  = 8
	segFlagsOff = 68
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: %s <file>...\n", os.Args[0])
		os.Exit(2)
	}

	failed := false
	for _, path := range os.Args[1:] {
		if err := check(path); err != nil {
			fmt.Fprintf(os.Stderr, "error: %s: %v\n", path, err)
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}

// check inspects one file.
func check(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	flagsOff, err := findDataConst(data)
	if errors.Is(err, errNotMachO) {
		fmt.Printf("skip %s: not a 64-bit Mach-O\n", path)
		return nil
	}
	if err != nil {
		return err
	}
	if flagsOff == 0 {
		return errors.New("no __DATA_CONST segment: the linker no longer emits the " +
			"read-only data layout this check is here to confirm")
	}

	flags := binary.LittleEndian.Uint32(data[flagsOff:])
	if flags&sgReadOnly == 0 {
		return fmt.Errorf("__DATA_CONST flags %#x lack SG_READ_ONLY; dyld will refuse to load this binary", flags)
	}

	fmt.Printf("ok   %s: __DATA_CONST is SG_READ_ONLY (flags %#x)\n", path, flags)
	return nil
}

var errNotMachO = errors.New("not a 64-bit little-endian Mach-O")

// findDataConst returns the file offset of the __DATA_CONST segment's flags
// field, or 0 if the segment is absent.
func findDataConst(data []byte) (flagsOff int, err error) {
	if len(data) < 32 || binary.LittleEndian.Uint32(data) != machMagic64LE {
		return 0, errNotMachO
	}
	ncmds := binary.LittleEndian.Uint32(data[16:])
	sizeofcmds := binary.LittleEndian.Uint32(data[20:])
	if uint64(32)+uint64(sizeofcmds) > uint64(len(data)) {
		return 0, errors.New("load commands run past the end of the file")
	}

	off := 32
	for i := uint32(0); i < ncmds; i++ {
		if off+8 > len(data) {
			return 0, errors.New("truncated load command")
		}
		cmd := binary.LittleEndian.Uint32(data[off:])
		cmdsize := binary.LittleEndian.Uint32(data[off+4:])
		if cmdsize < 8 || off+int(cmdsize) > len(data) {
			return 0, fmt.Errorf("load command %#x has a bad size %d", cmd, cmdsize)
		}

		if cmd == lcSegment64 {
			if cmdsize < uint32(segFlagsOff)+4 {
				return 0, errors.New("truncated LC_SEGMENT_64")
			}
			name := strings.TrimRight(string(data[off+segNameOff:off+segNameOff+16]), "\x00")
			if name == "__DATA_CONST" {
				flagsOff = off + segFlagsOff
			}
		}

		off += int(cmdsize)
	}
	return flagsOff, nil
}

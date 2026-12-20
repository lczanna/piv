//go:build windows

package server

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	compressAlgorithmXpress = 3
	compressRaw             = 0x20000000
	rtlCompressionXpress    = 0x0003
	rtlCompressionEngineMax = 0x0100
	rtlChunkSize            = 4096
	statusBufferTooSmall    = 0xC0000023
)

var (
	cabinetDLL             = windows.NewLazySystemDLL("Cabinet.dll")
	procCreateCompressor   = cabinetDLL.NewProc("CreateCompressor")
	procCloseCompressor    = cabinetDLL.NewProc("CloseCompressor")
	procCompress           = cabinetDLL.NewProc("Compress")
	procCreateDecompressor = cabinetDLL.NewProc("CreateDecompressor")
	procCloseDecompressor  = cabinetDLL.NewProc("CloseDecompressor")
	procDecompress         = cabinetDLL.NewProc("Decompress")
	ntdllDLL               = windows.NewLazySystemDLL("ntdll.dll")
	procRtlGetWorkspace    = ntdllDLL.NewProc("RtlGetCompressionWorkSpaceSize")
	procRtlCompressBuffer  = ntdllDLL.NewProc("RtlCompressBuffer")
)

func compressXpress(payload []byte) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PIV_XMLA_XPRESS_COMPRESSOR"))) {
	case "", "spec-xpress":
		return compressSSASXpressStream(payload, func(chunk []byte) ([]byte, error) {
			return compressXpressSpecBlock(chunk), nil
		}, true)
	case "cabinet-raw":
		return compressXpressCabinet(payload, compressAlgorithmXpress|compressRaw, true)
	case "rtl-xpress":
		return compressXpressRTL(payload, rtlCompressionXpress, false)
	case "rtl-xpress-max":
		return compressXpressRTL(payload, rtlCompressionXpress|rtlCompressionEngineMax, false)
	default:
		return nil, fmt.Errorf("unknown xpress compressor %q", os.Getenv("PIV_XMLA_XPRESS_COMPRESSOR"))
	}
}

func compressXpressCabinetRaw(payload []byte) ([]byte, error) {
	return compressXpressCabinet(payload, compressAlgorithmXpress|compressRaw, true)
}

func compressXpressCabinet(payload []byte, algorithm uint32, allowRawFallback bool) ([]byte, error) {
	handle, err := createCompressor(algorithm)
	if err != nil {
		return nil, err
	}
	defer closeCompressor(handle)

	return compressSSASXpressStream(payload, func(chunk []byte) ([]byte, error) {
		size, err := compressWithHandle(handle, chunk, nil)
		if err != nil {
			return nil, err
		}
		out := make([]byte, size)
		if _, err := compressWithHandle(handle, chunk, out); err != nil {
			return nil, err
		}
		return out, nil
	}, allowRawFallback)
}

func compressXpressRTL(payload []byte, formatAndEngine uint16, allowRawFallback bool) ([]byte, error) {
	compressor, err := newRTLBlockCompressor(formatAndEngine)
	if err != nil {
		return nil, err
	}
	return compressSSASXpressStream(payload, compressor, allowRawFallback)
}

func newRTLBlockCompressor(formatAndEngine uint16) (xpressBlockCompressor, error) {
	workspaceSize, err := rtlCompressionWorkspaceSize(formatAndEngine)
	if err != nil {
		return nil, err
	}
	workspace := make([]byte, workspaceSize)
	return func(chunk []byte) ([]byte, error) {
		outSize := len(chunk) + maxInt(len(chunk)/8, 64*1024)
		if outSize < 64*1024 {
			outSize = 64 * 1024
		}
		chunkOutSize := outSize
		for {
			out := make([]byte, chunkOutSize)
			written, err := rtlCompressBuffer(formatAndEngine, chunk, out, workspace)
			if err != nil {
				if isNTStatus(err, statusBufferTooSmall) {
					chunkOutSize *= 2
					continue
				}
				return nil, err
			}
			return out[:written], nil
		}
	}, nil
}

func decompressXpress(payload []byte) ([]byte, error) {
	var out bytes.Buffer
	var handle uintptr
	for offset := 0; offset < len(payload); {
		block, err := parseSSASXpressBlock(payload[offset:])
		if err != nil {
			if handle != 0 {
				closeDecompressor(handle)
			}
			return nil, err
		}
		offset += block.consumed
		if block.originalSize == 0 && len(block.payload) == 0 {
			continue
		}
		if len(block.payload) == block.originalSize {
			out.Write(block.payload)
			continue
		}
		if handle == 0 {
			handle, err = createDecompressor(compressAlgorithmXpress | compressRaw)
			if err != nil {
				return nil, err
			}
		}
		chunk := make([]byte, block.originalSize)
		written, err := decompressWithHandle(handle, block.payload, chunk)
		if err != nil {
			closeDecompressor(handle)
			return nil, err
		}
		out.Write(chunk[:written])
	}
	if handle != 0 {
		closeDecompressor(handle)
	}
	return out.Bytes(), nil
}

func rtlCompressionWorkspaceSize(formatAndEngine uint16) (int, error) {
	var compressSize uint32
	var fragmentSize uint32
	r1, _, callErr := procRtlGetWorkspace.Call(
		uintptr(formatAndEngine),
		uintptr(unsafe.Pointer(&compressSize)),
		uintptr(unsafe.Pointer(&fragmentSize)),
	)
	if uint32(r1) != 0 {
		return 0, ntstatusError("RtlGetCompressionWorkSpaceSize", uint32(r1), callErr)
	}
	return int(compressSize), nil
}

func rtlCompressBuffer(formatAndEngine uint16, payload []byte, out []byte, workspace []byte) (int, error) {
	var written uint32
	r1, _, callErr := procRtlCompressBuffer.Call(
		uintptr(formatAndEngine),
		slicePtr(payload),
		uintptr(uint32(len(payload))),
		slicePtr(out),
		uintptr(uint32(len(out))),
		uintptr(rtlChunkSize),
		uintptr(unsafe.Pointer(&written)),
		slicePtr(workspace),
	)
	if uint32(r1) != 0 {
		return 0, ntstatusError("RtlCompressBuffer", uint32(r1), callErr)
	}
	return int(written), nil
}

func createCompressor(algorithm uint32) (uintptr, error) {
	var handle uintptr
	r1, _, callErr := procCreateCompressor.Call(
		uintptr(algorithm),
		0,
		uintptr(unsafe.Pointer(&handle)),
	)
	if r1 == 0 {
		return 0, syscallError("CreateCompressor", callErr)
	}
	return handle, nil
}

func closeCompressor(handle uintptr) error {
	if handle == 0 {
		return nil
	}
	r1, _, callErr := procCloseCompressor.Call(handle)
	if r1 == 0 {
		return syscallError("CloseCompressor", callErr)
	}
	return nil
}

func compressWithHandle(handle uintptr, payload []byte, out []byte) (int, error) {
	var written uintptr
	r1, _, callErr := procCompress.Call(
		handle,
		slicePtr(payload),
		uintptr(len(payload)),
		slicePtr(out),
		uintptr(len(out)),
		uintptr(unsafe.Pointer(&written)),
	)
	if r1 == 0 {
		if len(out) == 0 && callErr == windows.ERROR_INSUFFICIENT_BUFFER && written > 0 {
			return int(written), nil
		}
		return 0, syscallError("Compress", callErr)
	}
	return int(written), nil
}

func createDecompressor(algorithm uint32) (uintptr, error) {
	var handle uintptr
	r1, _, callErr := procCreateDecompressor.Call(
		uintptr(algorithm),
		0,
		uintptr(unsafe.Pointer(&handle)),
	)
	if r1 == 0 {
		return 0, syscallError("CreateDecompressor", callErr)
	}
	return handle, nil
}

func closeDecompressor(handle uintptr) error {
	if handle == 0 {
		return nil
	}
	r1, _, callErr := procCloseDecompressor.Call(handle)
	if r1 == 0 {
		return syscallError("CloseDecompressor", callErr)
	}
	return nil
}

func decompressWithHandle(handle uintptr, payload []byte, out []byte) (int, error) {
	var written uintptr
	r1, _, callErr := procDecompress.Call(
		handle,
		slicePtr(payload),
		uintptr(len(payload)),
		slicePtr(out),
		uintptr(len(out)),
		uintptr(unsafe.Pointer(&written)),
	)
	if r1 == 0 {
		if len(out) == 0 && callErr == windows.ERROR_INSUFFICIENT_BUFFER && written > 0 {
			return int(written), nil
		}
		return 0, syscallError("Decompress", callErr)
	}
	return int(written), nil
}

func slicePtr(buf []byte) uintptr {
	if len(buf) == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(&buf[0]))
}

func syscallError(op string, err error) error {
	if err == nil || err == windows.ERROR_SUCCESS {
		return fmt.Errorf("%s failed", op)
	}
	return fmt.Errorf("%s failed: %w", op, err)
}

func ntstatusError(op string, status uint32, err error) error {
	if err != nil && err != windows.ERROR_SUCCESS {
		return fmt.Errorf("%s failed: status=0x%08X err=%w", op, status, err)
	}
	return fmt.Errorf("%s failed: status=0x%08X", op, status)
}

func isNTStatus(err error, status uint32) bool {
	return strings.Contains(err.Error(), fmt.Sprintf("status=0x%08X", status))
}

func maxInt(a int, b int) int {
	if a > b {
		return a
	}
	return b
}

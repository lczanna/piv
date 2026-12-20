package server

import (
	"encoding/binary"
	"sync"
)

const (
	specXpressMaxOffset = 8192
	specXpressMinMatch  = 3
)

var specXpressHashTablePool = sync.Pool{
	New: func() any {
		return make([]int, 1<<16)
	},
}

func compressXpressSpecBlock(payload []byte) []byte {
	if len(payload) == 0 {
		return nil
	}
	hashTable := specXpressHashTablePool.Get().([]int)
	defer specXpressHashTablePool.Put(hashTable)
	for i := range hashTable {
		hashTable[i] = -1
	}
	out := make([]byte, 4, len(payload)+len(payload)/8+256)
	flagPos := 0
	var flags uint32
	flagCount := 0
	lastLengthHalfBytePos := -1

	for pos := 0; pos < len(payload); {
		offset, matchLen := specXpressFindMatch(payload, pos, hashTable)
		if matchLen >= specXpressMinMatch {
			out, lastLengthHalfBytePos = specXpressEncodeMatch(out, offset, matchLen, lastLengthHalfBytePos)
			specXpressPrimeHashes(payload, pos+1, pos+matchLen, hashTable)
			pos += matchLen
			flags = (flags << 1) | 1
		} else {
			out = append(out, payload[pos])
			pos++
			flags <<= 1
		}
		flagCount++
		if flagCount == 32 {
			binary.LittleEndian.PutUint32(out[flagPos:flagPos+4], flags)
			flagPos = len(out)
			out = append(out, 0, 0, 0, 0)
			flags = 0
			flagCount = 0
		}
	}
	if flagCount == 0 {
		flags = 0xFFFFFFFF
	} else {
		flags = (flags << uint(32-flagCount)) | ((uint32(1) << uint(32-flagCount)) - 1)
	}
	binary.LittleEndian.PutUint32(out[flagPos:flagPos+4], flags)
	return out
}

func specXpressFindMatch(payload []byte, pos int, hashTable []int) (offset int, matchLen int) {
	if pos+specXpressMinMatch > len(payload) {
		return 0, 0
	}
	h := specXpressHash(payload[pos], payload[pos+1], payload[pos+2])
	candidate := hashTable[h]
	hashTable[h] = pos
	if candidate < 0 || pos-candidate > specXpressMaxOffset {
		return 0, 0
	}
	if payload[candidate] != payload[pos] || payload[candidate+1] != payload[pos+1] || payload[candidate+2] != payload[pos+2] {
		return 0, 0
	}
	end := len(payload) - pos
	matchLen = specXpressMinMatch
	for matchLen < end && payload[candidate+matchLen] == payload[pos+matchLen] {
		matchLen++
	}
	return pos - candidate, matchLen
}

func specXpressPrimeHashes(payload []byte, start int, end int, hashTable []int) {
	if start < 0 {
		start = 0
	}
	if end > len(payload) {
		end = len(payload)
	}
	for pos := start; pos+specXpressMinMatch <= end; pos++ {
		h := specXpressHash(payload[pos], payload[pos+1], payload[pos+2])
		hashTable[h] = pos
	}
}

func specXpressEncodeMatch(out []byte, offset int, matchLen int, lastLengthHalfBytePos int) ([]byte, int) {
	encodedLen := matchLen - specXpressMinMatch
	token := uint16((offset-1)<<3) | uint16(minInt(encodedLen, 7))
	var tmp [2]byte
	binary.LittleEndian.PutUint16(tmp[:], token)
	out = append(out, tmp[:]...)
	if encodedLen < 7 {
		return out, lastLengthHalfBytePos
	}
	encodedLen -= 7
	if lastLengthHalfBytePos < 0 {
		lastLengthHalfBytePos = len(out)
		if encodedLen < 15 {
			out = append(out, byte(encodedLen))
			return out, lastLengthHalfBytePos
		}
		out = append(out, 15)
	} else {
		if encodedLen < 15 {
			out[lastLengthHalfBytePos] |= byte(encodedLen << 4)
			return out, -1
		}
		out[lastLengthHalfBytePos] |= 15 << 4
		lastLengthHalfBytePos = -1
	}
	encodedLen -= 15
	if encodedLen < 255 {
		out = append(out, byte(encodedLen))
		return out, lastLengthHalfBytePos
	}
	out = append(out, 255)
	encodedLen += 7 + 15
	if encodedLen < 1<<16 {
		var extra [2]byte
		binary.LittleEndian.PutUint16(extra[:], uint16(encodedLen))
		out = append(out, extra[:]...)
		return out, lastLengthHalfBytePos
	}
	out = append(out, 0, 0)
	var extra [4]byte
	binary.LittleEndian.PutUint32(extra[:], uint32(encodedLen))
	out = append(out, extra[:]...)
	return out, lastLengthHalfBytePos
}

func specXpressHash(a byte, b byte, c byte) int {
	key := uint32(a)<<16 | uint32(b)<<8 | uint32(c)
	return int((key * 2654435761) >> 16)
}

func minInt(a int, b int) int {
	if a < b {
		return a
	}
	return b
}

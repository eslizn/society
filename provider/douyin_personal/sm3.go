package douyinpersonal

import (
	"encoding/binary"
	"encoding/hex"
	"math/bits"
)

var sm3IV = [8]uint32{
	0x7380166f, 0x4914b2b9, 0x172442d7, 0xda8a0600,
	0xa96f30bc, 0x163138aa, 0xe38dee4d, 0xb0fb0e4e,
}

func sm3Tj(j int) uint32 {
	if j < 16 {
		return 0x79CC4519
	}
	return 0x7A879D8A
}

func sm3FF(x, y, z uint32, j int) uint32 {
	if j < 16 {
		return x ^ y ^ z
	}
	return (x & y) | (x & z) | (y & z)
}

func sm3GG(x, y, z uint32, j int) uint32 {
	if j < 16 {
		return x ^ y ^ z
	}
	return (x & y) | (^x & z)
}

func sm3P0(x uint32) uint32 {
	return x ^ bits.RotateLeft32(x, 9) ^ bits.RotateLeft32(x, 17)
}

func sm3P1(x uint32) uint32 {
	return x ^ bits.RotateLeft32(x, 15) ^ bits.RotateLeft32(x, 23)
}

func sm3CF(v [8]uint32, block []byte) [8]uint32 {
	var w [68]uint32
	for i := range 16 {
		w[i] = binary.BigEndian.Uint32(block[i*4 : i*4+4])
	}
	for j := 16; j < 68; j++ {
		w[j] = sm3P1(w[j-16]^w[j-9]^bits.RotateLeft32(w[j-3], 15)) ^
			bits.RotateLeft32(w[j-13], 7) ^ w[j-6]
	}
	var w1 [64]uint32
	for j := range 64 {
		w1[j] = w[j] ^ w[j+4]
	}

	a, b, c, d, e, f, g, h := v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]
	for j := range 64 {
		rotA12 := bits.RotateLeft32(a, 12)
		ss1 := bits.RotateLeft32(rotA12+e+bits.RotateLeft32(sm3Tj(j), j%32), 7)
		ss2 := ss1 ^ rotA12
		tt1 := sm3FF(a, b, c, j) + d + ss2 + w1[j]
		tt2 := sm3GG(e, f, g, j) + h + ss1 + w[j]
		d = c
		c = bits.RotateLeft32(b, 9)
		b = a
		a = tt1
		h = g
		g = bits.RotateLeft32(f, 19)
		f = e
		e = sm3P0(tt2)
	}

	return [8]uint32{
		a ^ v[0], b ^ v[1], c ^ v[2], d ^ v[3],
		e ^ v[4], f ^ v[5], g ^ v[6], h ^ v[7],
	}
}

// SM3Sum computes the GM/T 0004-2012 SM3 digest of msg.
func SM3Sum(msg []byte) [32]byte {
	bitLen := uint64(len(msg)) * 8
	buf := make([]byte, len(msg), len(msg)+72)
	copy(buf, msg)
	buf = append(buf, 0x80)
	for len(buf)%64 != 56 {
		buf = append(buf, 0x00)
	}
	var lenBytes [8]byte
	binary.BigEndian.PutUint64(lenBytes[:], bitLen)
	buf = append(buf, lenBytes[:]...)

	v := sm3IV
	for i := 0; i < len(buf); i += 64 {
		v = sm3CF(v, buf[i:i+64])
	}

	var out [32]byte
	for i, word := range v {
		binary.BigEndian.PutUint32(out[i*4:i*4+4], word)
	}
	return out
}

// SM3Hex returns the lowercase hexadecimal GM/T 0004-2012 SM3 digest of msg.
func SM3Hex(msg []byte) string {
	sum := SM3Sum(msg)
	return hex.EncodeToString(sum[:])
}

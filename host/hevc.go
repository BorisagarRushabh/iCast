package main

// Small HEVC helpers for the stock-device backend: reading the picture size out of an
// SPS, and unpacking the parameter sets from an hvcC record.

import (
	"encoding/binary"
	"errors"
)

const (
	hevcNalVPS = 32
	hevcNalSPS = 33
	hevcNalPPS = 34
)

func hevcNalType(nal []byte) int {
	if len(nal) < 2 {
		return -1
	}
	return int(nal[0]>>1) & 0x3F
}

// bitReader reads an RBSP (emulation-prevention bytes already removed).
type bitReader struct {
	b   []byte
	pos int
	err error
}

func (r *bitReader) bit() uint32 {
	if r.pos >= len(r.b)*8 {
		r.err = errors.New("hevc: read past end of SPS")
		return 0
	}
	v := (r.b[r.pos/8] >> (7 - uint(r.pos%8))) & 1
	r.pos++
	return uint32(v)
}

func (r *bitReader) bits(n int) uint32 {
	var v uint32
	for i := 0; i < n; i++ {
		v = v<<1 | r.bit()
	}
	return v
}

func (r *bitReader) skip(n int) { r.pos += n }

func (r *bitReader) ue() uint32 {
	zeros := 0
	for r.bit() == 0 && r.err == nil && zeros < 32 {
		zeros++
	}
	if zeros == 0 {
		return 0
	}
	return (1 << uint(zeros)) - 1 + r.bits(zeros)
}

// rbsp strips emulation-prevention bytes (00 00 03 -> 00 00).
func rbsp(nal []byte) []byte {
	out := make([]byte, 0, len(nal))
	zeros := 0
	for _, c := range nal {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		out = append(out, c)
	}
	return out
}

// hevcSPSSize returns the displayed picture size described by an SPS NAL unit.
func hevcSPSSize(sps []byte) (int, int, error) {
	if hevcNalType(sps) != hevcNalSPS {
		return 0, 0, errors.New("hevc: not an SPS")
	}
	r := &bitReader{b: rbsp(sps[2:])} // skip the 2-byte NAL header
	r.skip(4)                         // sps_video_parameter_set_id
	maxSub := int(r.bits(3))          // sps_max_sub_layers_minus1
	r.skip(1)                         // sps_temporal_id_nesting_flag
	// profile_tier_level: 88 bits of general profile, then 8 bits of general level
	r.skip(96)
	profilePresent := make([]bool, maxSub)
	levelPresent := make([]bool, maxSub)
	for i := 0; i < maxSub; i++ {
		profilePresent[i] = r.bit() == 1
		levelPresent[i] = r.bit() == 1
	}
	if maxSub > 0 {
		r.skip(2 * (8 - maxSub))
	}
	for i := 0; i < maxSub; i++ {
		if profilePresent[i] {
			r.skip(88)
		}
		if levelPresent[i] {
			r.skip(8)
		}
	}
	r.ue() // sps_seq_parameter_set_id
	chroma := r.ue()
	if chroma == 3 {
		r.skip(1) // separate_colour_plane_flag
	}
	w := int(r.ue())
	h := int(r.ue())
	if r.bit() == 1 { // conformance_window_flag
		subW, subH := 1, 1
		if chroma == 1 {
			subW, subH = 2, 2
		} else if chroma == 2 {
			subW = 2
		}
		left, right, top, bottom := int(r.ue()), int(r.ue()), int(r.ue()), int(r.ue())
		w -= subW * (left + right)
		h -= subH * (top + bottom)
	}
	if r.err != nil {
		return 0, 0, r.err
	}
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return 0, 0, errors.New("hevc: implausible picture size in SPS")
	}
	return w, h, nil
}

// hvccParameterSets returns the VPS/SPS/PPS NAL units stored in an hvcC record.
func hvccParameterSets(hvcc []byte) ([][]byte, error) {
	if len(hvcc) < 23 {
		return nil, errors.New("hevc: hvcC record too short")
	}
	var out [][]byte
	p := 22
	arrays := int(hvcc[p])
	p++
	for a := 0; a < arrays; a++ {
		if p+3 > len(hvcc) {
			return nil, errors.New("hevc: truncated hvcC array")
		}
		count := int(binary.BigEndian.Uint16(hvcc[p+1:]))
		p += 3
		for i := 0; i < count; i++ {
			if p+2 > len(hvcc) {
				return nil, errors.New("hevc: truncated hvcC NAL length")
			}
			n := int(binary.BigEndian.Uint16(hvcc[p:]))
			p += 2
			if p+n > len(hvcc) {
				return nil, errors.New("hevc: truncated hvcC NAL")
			}
			out = append(out, hvcc[p:p+n])
			p += n
		}
	}
	return out, nil
}

// annexB joins NAL units with start codes.
func annexB(nals ...[]byte) []byte {
	var out []byte
	for _, n := range nals {
		out = append(out, 0, 0, 0, 1)
		out = append(out, n...)
	}
	return out
}

// splitLengthPrefixed splits a buffer of (u32 length, NAL) records.
func splitLengthPrefixed(b []byte) ([][]byte, error) {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, errors.New("hevc: truncated NAL length")
		}
		n := int(binary.BigEndian.Uint32(b))
		if n <= 0 || n > len(b)-4 {
			return nil, errors.New("hevc: bad NAL length")
		}
		out = append(out, b[4:4+n])
		b = b[4+n:]
	}
	return out, nil
}

package media

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
)

var mp3Rates = [3][3]int64{{44100, 48000, 32000}, {22050, 24000, 16000}, {11025, 12000, 8000}}
var mp3Bits = [2][3][15]int64{
	{{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448}, {0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384}, {0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}},
	{{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256}, {0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}, {0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}},
}

// mp3Frame reads a frame header and returns the size in bytes, the number of samples and the sample rate.
func mp3Frame(b []byte) (size, samples, rate int64) {
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe0 != 0xe0 {
		return
	}
	version, layer, br, sr, pad := b[1]>>3&3, b[1]>>1&3, b[2]>>4, b[2]>>2&3, int64(b[2]>>1&1)
	if version == 1 || layer == 0 || br == 0 || br == 15 || sr == 3 {
		return
	}
	v, l := 0, int(3-layer) // l: 0 is layer I, 1 is II, 2 is III
	switch version {
	case 2:
		v = 1
	case 0:
		v = 2
	}
	rate = mp3Rates[v][sr]
	bits := mp3Bits[min(v, 1)][l][br] * 1000
	switch {
	case l == 0:
		return (12*bits/rate + pad) * 4, 384, rate
	case l == 2 && v > 0:
		return 72*bits/rate + pad, 576, rate
	}
	return 144*bits/rate + pad, 1152, rate
}

func (f *File) openMP3() error {
	p := int64(0)
	h := make([]byte, 10)
	for range 4 { // some programs write more than one tag
		if n, _ := f.r.ReadAt(h, p); n == 10 && string(h[:3]) == "ID3" {
			p += 10 + (int64(h[6]&127)<<21 | int64(h[7]&127)<<14 | int64(h[8]&127)<<7 | int64(h[9]&127))
			if h[5]&16 != 0 {
				p += 10
			}
		}
	}
	if p >= f.size {
		return ErrBroken
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f.r, p, f.size-p), 1<<16)
	at, lost := int64(0), int64(0)
	for {
		b, _ := r.Peek(4)
		if len(b) < 4 {
			break
		}
		if string(b[:3]) == "TAG" || string(b) == "APET" {
			break
		}
		size, samples, rate := mp3Frame(b)
		ok := size >= 8 && (f.scale == 0 || rate == f.scale)
		if ok && (lost > 0 || len(f.packets) < 4) { // the next frame must follow at once
			next, _ := r.Peek(int(size) + 4)
			if len(next) >= int(size)+4 {
				_, _, again := mp3Frame(next[size:])
				ok = again == rate || string(next[size:size+3]) == "TAG"
			} else if len(next) < int(size) || len(f.packets) == 0 && lost > 0 {
				ok = false
			}
		}
		if !ok {
			if len(f.packets) == 0 && lost > 4096 {
				return ErrBroken
			}
			if lost++; lost > 1<<20 {
				break
			}
			_, _ = r.Discard(1)
			p++
			continue
		}
		if p+size > f.size {
			f.Damaged = true
			break
		}
		if lost > 0 && len(f.packets) > 0 {
			f.Damaged = true
		}
		lost, f.scale = 0, rate
		info := false
		if at == 0 && len(f.packets) == 0 {
			first, _ := r.Peek(int(min(size, 64)))
			info = bytes.Contains(first, []byte("Xing")) || bytes.Contains(first, []byte("Info")) || bytes.Contains(first, []byte("VBRI"))
		}
		if !info {
			if err := f.add(packet{off: p, size: int32(size), at: at}); err != nil {
				return err
			}
			at += samples
		}
		_, _ = r.Discard(int(size))
		p += size
	}
	if len(f.packets) < 4 {
		return ErrBroken
	}
	f.end = at
	return nil
}

var oggTable = func() (t [256]uint32) {
	for i := range t {
		c := uint32(i) << 24
		for range 8 {
			if c&0x80000000 != 0 {
				c = c<<1 ^ 0x04c11db7
			} else {
				c <<= 1
			}
		}
		t[i] = c
	}
	return
}()

func oggSum(b []byte) uint32 {
	c := uint32(0)
	for _, v := range b {
		c = c<<8 ^ oggTable[byte(c>>24)^v]
	}
	return c
}

// page reads one Ogg page with a correct checksum.
func (f *File) page(off int64) []byte {
	h := make([]byte, 27+255)
	n, _ := f.r.ReadAt(h, off)
	if n < 28 || string(h[:4]) != "OggS" || h[4] != 0 || n < 27+int(h[26]) {
		return nil
	}
	size := 27 + int(h[26])
	for _, v := range h[27:size] {
		size += int(v)
	}
	if off+int64(size) > f.size {
		return nil
	}
	b := make([]byte, size)
	if _, err := f.r.ReadAt(b, off); err != nil && err != io.EOF {
		return nil
	}
	sum := binary.LittleEndian.Uint32(b[22:])
	clear(b[22:26])
	if oggSum(b) != sum {
		return nil
	}
	return b
}

func (f *File) openOgg() error {
	var serial uint32
	heads, need, at := 0, 0, int64(0)
	for p := int64(0); p < f.size; {
		b := f.page(p)
		if b == nil {
			f.Damaged = true
			break
		}
		size := int64(len(b))
		pk := packet{off: p, size: int32(size), at: at, flag: b[5]}
		p += size
		id, body := binary.LittleEndian.Uint32(b[14:]), b[27+int(b[26]):]
		if b[5]&2 != 0 {
			switch {
			case need > 0:
				if len(f.packets) > 0 { // a second recording was joined to the first
					f.Damaged = true
					p = f.size
				}
				continue
			case len(body) >= 19 && string(body[:8]) == "OpusHead":
				serial, need, f.scale, f.preskip = id, 2, 48000, int64(binary.LittleEndian.Uint16(body[10:]))
			case len(body) >= 16 && string(body[:7]) == "\x01vorbis":
				serial, need, f.scale = id, 3, int64(binary.LittleEndian.Uint32(body[12:]))
				if f.scale < 8000 || f.scale > 192000 {
					return ErrBroken
				}
			default:
				continue
			}
		}
		if need == 0 || id != serial {
			continue
		}
		if heads < need {
			for _, v := range b[27 : 27+int(b[26])] {
				if v < 255 {
					heads++
				}
			}
			if len(f.ogg) > 4096 {
				return ErrBroken
			}
			f.ogg = append(f.ogg, pk)
			continue
		}
		g := int64(binary.LittleEndian.Uint64(b[6:]))
		if g == -1 {
			g = at
		}
		if len(f.packets) == 0 && g > 0 { // a stream may begin at any position: count the first page as at most two seconds
			pk.at = max(0, g-2*f.scale)
			if pk.at > 0 {
				f.Rewrite = true
			}
		}
		if g < at || g-at > 3600*f.scale && len(f.packets) > 0 {
			f.Damaged = true
			break
		}
		if err := f.add(pk); err != nil {
			return err
		}
		at = g
	}
	if len(f.packets) == 0 {
		return ErrBroken
	}
	if first := f.packets[0].at; first > 0 {
		for i := range f.packets {
			f.packets[i].at -= first
		}
		at -= first
	}
	f.end = at
	return nil
}

func (f *File) writeOgg(w io.Writer, ps []packet) error {
	for len(ps) > 1 && ps[0].flag&1 != 0 { // a page that continues a packet cannot be first
		ps = ps[1:]
	}
	seq := uint32(0)
	put := func(p packet, granule int64, flags byte) error {
		b := f.page(p.off)
		if b == nil {
			return ErrBroken
		}
		b[5] = flags
		binary.LittleEndian.PutUint64(b[6:], uint64(granule))
		binary.LittleEndian.PutUint32(b[18:], seq)
		seq++
		binary.LittleEndian.PutUint32(b[22:], oggSum(b))
		_, err := w.Write(b)
		return err
	}
	for _, p := range f.ogg {
		if err := put(p, 0, p.flag&^4); err != nil {
			return err
		}
	}
	base, end := ps[0].at, f.stop(ps)
	for i, p := range ps {
		g, fl := end, p.flag&^6
		if i+1 < len(ps) {
			g = ps[i+1].at
		} else {
			fl |= 4
		}
		if err := put(p, g-base, fl); err != nil {
			return err
		}
	}
	return nil
}

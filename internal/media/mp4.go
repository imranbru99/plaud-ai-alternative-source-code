package media

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// errCut means that sound lies behind the end of a file that was cut off.
var errCut = errors.New("sound is missing")

// boxes walks through the boxes inside b.
func boxes(b []byte, fn func(kind string, body []byte)) {
	for len(b) >= 8 {
		n, h := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		if n == 1 && len(b) >= 16 {
			n, h = binary.BigEndian.Uint64(b[8:]), 16
		} else if n == 0 {
			n = uint64(len(b))
		}
		if n < h || n > uint64(len(b)) {
			return
		}
		fn(string(b[4:8]), b[h:n])
		b = b[n:]
	}
}

// inside returns the first box at a path such as mdia/minf/stbl.
func inside(b []byte, path ...string) []byte {
	for _, want := range path {
		var next []byte
		boxes(b, func(k string, body []byte) {
			if k == want && next == nil {
				next = body
			}
		})
		if next == nil {
			return nil
		}
		b = next
	}
	return b
}

func be32(b []byte, i int) int64 {
	if i < 0 || i+4 > len(b) {
		return 0
	}
	return int64(binary.BigEndian.Uint32(b[i:]))
}

func be64(b []byte, i int) int64 {
	if i < 0 || i+8 > len(b) {
		return 0
	}
	return int64(binary.BigEndian.Uint64(b[i:]) & math.MaxInt64)
}

type trackDefaults struct{ id, dur, size int64 }

func (f *File) openMP4() error {
	var moov []byte
	var def trackDefaults
	at, total, fragments := int64(0), int64(0), false
	put := func(off, size, dur int64) error {
		// a sample without bytes would let a small file claim millions of them
		if total += size; size < 1 || size > 1<<24 || total > f.size || dur < 0 || at > math.MaxInt64/4 {
			return ErrBroken
		}
		if off >= 0 && off+size > f.size {
			return errCut
		}
		err := f.add(packet{off: off, size: int32(size), at: at})
		at += dur
		return err
	}
	h := make([]byte, 16)
	for p, n := int64(0), 0; p < f.size && n < MaxPackets; n++ {
		if k, _ := f.r.ReadAt(h, p); k < 8 {
			break
		}
		size, head, kind := be32(h, 0), int64(8), string(h[4:8])
		if size == 1 {
			size, head = be64(h, 8), 16
		} else if size == 0 {
			size = f.size - p
		}
		if size < head || size > f.size-p {
			f.Damaged = true
			if size < head || kind != "mdat" {
				break
			}
			size = f.size - p
		}
		switch kind {
		case "moov":
			if moov != nil || size > 96<<20 {
				return ErrBroken
			}
			if moov = make([]byte, size-head); len(moov) > 0 {
				if _, err := f.r.ReadAt(moov, p+head); err != nil && err != io.EOF {
					return ErrBroken
				}
			}
			var err error
			if def, err = f.trackMP4(moov, put); err == errCut {
				f.Damaged = true
			} else if err != nil {
				return err
			}
		case "moof":
			if f.head == nil {
				return ErrBroken
			}
			b := f.bytes(p+head, size-head)
			if b == nil {
				return ErrBroken
			}
			fragments = true
			var err error
			boxes(b, func(k string, body []byte) {
				if k == "traf" && err == nil {
					err = fragment(body, p, def, &at, put)
				}
			})
			if err == errCut {
				f.Damaged, p = true, f.size
			} else if err != nil {
				return err
			}
		}
		p += size
	}
	if f.head == nil || len(f.packets) == 0 {
		return ErrBroken
	}
	f.end, f.Rewrite = at, fragments
	return nil
}

func (f *File) trackMP4(moov []byte, put func(off, size, dur int64) error) (def trackDefaults, err error) {
	boxes(moov, func(k string, trak []byte) {
		if k != "trak" || f.head != nil || err != nil {
			return
		}
		mdia := inside(trak, "mdia")
		if hdlr := inside(mdia, "hdlr"); len(hdlr) < 12 || string(hdlr[8:12]) != "soun" {
			return
		}
		mdhd, tkhd, stbl := inside(mdia, "mdhd"), inside(trak, "tkhd"), inside(mdia, "minf", "stbl")
		if len(mdhd) < 20 || len(tkhd) < 20 {
			return
		}
		f.scale, def.id = be32(mdhd, 12), be32(tkhd, 12)
		if mdhd[0] == 1 {
			f.scale = be32(mdhd, 20)
		}
		if tkhd[0] == 1 {
			def.id = be32(tkhd, 20)
		}
		stsd := inside(stbl, "stsd")
		if f.scale < 1 || f.scale > 1e7 || len(stsd) < 16 || len(stsd) > 1<<20 {
			err = ErrBroken
			return
		}
		f.head = stsd
		err = samples(stbl, put)
	})
	boxes(inside(moov, "mvex"), func(k string, b []byte) {
		if k == "trex" && be32(b, 4) == def.id {
			def.dur, def.size = be32(b, 12), be32(b, 16)
		}
	})
	return def, err
}

// samples reads the tables of an ordinary file.
func samples(stbl []byte, put func(off, size, dur int64) error) error {
	stts, stsc, stsz, stco, wide := inside(stbl, "stts"), inside(stbl, "stsc"), inside(stbl, "stsz"), inside(stbl, "stco"), 4
	if stco == nil {
		stco, wide = inside(stbl, "co64"), 8
	}
	count, same := be32(stsz, 8), be32(stsz, 4)
	if count == 0 {
		return nil // the sound follows in fragments
	}
	if count > MaxPackets {
		return ErrLong
	}
	if same == 0 && int64(len(stsz)) < 12+4*count {
		return ErrBroken
	}
	chunks, runs, times := be32(stco, 4), be32(stsc, 4), be32(stts, 4)
	if int64(len(stco)) < 8+chunks*int64(wide) || int64(len(stsc)) < 8+runs*12 || int64(len(stts)) < 8+times*8 || runs == 0 {
		return ErrBroken
	}
	n, run, tr, left, dur := int64(0), int64(0), int64(0), int64(0), int64(0)
	for c := int64(0); c < chunks && n < count; c++ {
		for run+1 < runs && be32(stsc, int(8+(run+1)*12)) <= c+1 {
			run++
		}
		off := be32(stco, int(8+c*4))
		if wide == 8 {
			off = be64(stco, int(8+c*8))
		}
		for k := be32(stsc, int(8+run*12+4)); k > 0 && n < count; k-- {
			size := same
			if same == 0 {
				size = be32(stsz, int(12+n*4))
			}
			for left == 0 && tr < times {
				left, dur = be32(stts, int(8+tr*8)), be32(stts, int(12+tr*8))
				tr++
			}
			left--
			if err := put(off, size, dur); err != nil {
				return err
			}
			off += size
			n++
		}
	}
	return nil
}

// fragment reads a part that a browser or phone wrote while it was recording.
func fragment(traf []byte, moof int64, def trackDefaults, at *int64, put func(off, size, dur int64) error) error {
	tfhd := inside(traf, "tfhd")
	if len(tfhd) < 8 || be32(tfhd, 4) != def.id {
		return nil
	}
	fl, i, base := be32(tfhd, 0)&0xffffff, 8, moof
	if fl&1 != 0 {
		base = be64(tfhd, i)
		i += 8
	}
	if fl&2 != 0 {
		i += 4
	}
	if fl&8 != 0 {
		def.dur = be32(tfhd, i)
		i += 4
	}
	if fl&16 != 0 {
		def.size = be32(tfhd, i)
	}
	if t := inside(traf, "tfdt"); len(t) >= 8 {
		v := be32(t, 4)
		if t[0] == 1 {
			v = be64(t, 4)
		}
		if v > *at && v < math.MaxInt64/8 {
			*at = v
		}
	}
	var err error
	next := base
	boxes(traf, func(k string, b []byte) {
		if k != "trun" || len(b) < 8 || err != nil {
			return
		}
		fl, n, i, off := be32(b, 0)&0xffffff, be32(b, 4), 8, next
		if fl&1 != 0 {
			off = base + int64(int32(be32(b, i)))
			i += 4
		}
		if fl&4 != 0 {
			i += 4
		}
		each := 0
		for _, bit := range []int64{0x100, 0x200, 0x400, 0x800} {
			if fl&bit != 0 {
				each += 4
			}
		}
		if n > MaxPackets || int64(len(b)-i) < n*int64(each) {
			err = ErrBroken
			return
		}
		for ; n > 0 && err == nil; n-- {
			dur, size, j := def.dur, def.size, i
			if fl&0x100 != 0 {
				dur = be32(b, j)
				j += 4
			}
			if fl&0x200 != 0 {
				size = be32(b, j)
			}
			i += each
			err = put(off, size, dur)
			off += size
		}
		next = off
	})
	return err
}

func box(kind string, parts ...[]byte) []byte {
	body := join(parts...)
	return join(binary.BigEndian.AppendUint32(nil, uint32(len(body)+8)), []byte(kind), body)
}

func words(ns ...int64) []byte {
	b := make([]byte, 0, len(ns)*4)
	for _, n := range ns {
		b = binary.BigEndian.AppendUint32(b, uint32(n))
	}
	return b
}

// writeMP4 writes an ordinary file with its index in front.
func (f *File) writeMP4(w io.Writer, ps []packet) error {
	end := f.stop(ps)
	length := end - ps[0].at
	times, sizes, sum := []int64{}, []int64{0, 0, int64(len(ps))}, int64(0)
	for i, p := range ps {
		d := end - p.at
		if i+1 < len(ps) {
			d = ps[i+1].at - p.at
		}
		if k := len(times); k >= 2 && times[k-1] == d {
			times[k-2]++
		} else {
			times = append(times, 1, d)
		}
		sizes, sum = append(sizes, int64(p.size)), sum+int64(p.size)
	}
	if sum > math.MaxUint32-1<<26 || length > math.MaxUint32 {
		return ErrLong
	}
	unit := []int64{0x10000, 0, 0, 0, 0x10000, 0, 0, 0, 0x40000000}
	ms := length / f.scale * 1000
	ftyp := box("ftyp", []byte("M4A \x00\x00\x00\x00M4A mp42isom"))
	moov := func(first int64) []byte {
		stbl := box("stbl", box("stsd", f.head), box("stts", words(append([]int64{0, int64(len(times) / 2)}, times...)...)), box("stsc", words(0, 1, 1, int64(len(ps)), 1)), box("stsz", words(sizes...)), box("stco", words(0, 1, first)))
		mdia := box("mdia", box("mdhd", words(0, 0, 0, f.scale, length, 0x55c40000)), box("hdlr", words(0, 0), []byte("soun"), words(0, 0, 0), []byte{0}), box("minf", box("smhd", words(0, 0)), box("dinf", box("dref", words(0, 1), box("url ", words(1)))), stbl))
		return box("moov", box("mvhd", words(append(append([]int64{0, 0, 0, 1000, ms, 0x10000, 0x1000000, 0, 0}, unit...), 0, 0, 0, 0, 0, 0, 2)...)),
			box("trak", box("tkhd", words(append(append([]int64{7, 0, 0, 1, 0, ms, 0, 0, 0, 0x1000000}, unit...), 0, 0)...)), mdia))
	}
	first := int64(len(ftyp) + len(moov(0)) + 8)
	if _, err := w.Write(join(ftyp, moov(first), words(sum+8), []byte("mdat"))); err != nil {
		return err
	}
	for _, p := range ps {
		if err := f.copy(w, p); err != nil {
			return err
		}
	}
	return nil
}

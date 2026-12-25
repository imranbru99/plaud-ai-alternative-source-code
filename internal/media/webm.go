package media

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
)

// element reads an EBML element head. A size of -1 means unknown, as browsers write it while recording.
func (f *File) element(p int64) (id uint32, size, body int64, ok bool) {
	var b [12]byte
	n, _ := f.r.ReadAt(b[:], p)
	if n < 2 || b[0] < 0x10 {
		return
	}
	l := 1
	for b[0]&(0x80>>(l-1)) == 0 {
		l++
	}
	if n < l+1 || b[l] == 0 {
		return
	}
	for _, v := range b[:l] {
		id = id<<8 | uint32(v)
	}
	k := 1
	for b[l]&(0x80>>(k-1)) == 0 {
		k++
	}
	if n < l+k {
		return
	}
	size = int64(b[l] & (0xff >> k))
	unknown := size == int64(0xff>>k)
	for _, v := range b[l+1 : l+k] {
		size = size<<8 | int64(v)
		unknown = unknown && v == 0xff
	}
	if unknown {
		size = -1
	}
	return id, size, p + int64(l+k), true
}

func number(b []byte) int64 {
	if len(b) > 8 {
		return -1
	}
	n := uint64(0)
	for _, v := range b {
		n = n<<8 | uint64(v)
	}
	return int64(n & math.MaxInt64)
}

func (f *File) bytes(p, n int64) []byte {
	if n < 0 || n > 4<<20 || p+n > f.size {
		return nil
	}
	b := make([]byte, n)
	if _, err := f.r.ReadAt(b, p); err != nil && err != io.EOF {
		return nil
	}
	return b
}

const (
	idSegment, idInfo, idTracks, idCluster, idCues = 0x18538067, 0x1549A966, 0x1654AE6B, 0x1F43B675, 0x1C53BB6B
)

func (f *File) openWebM() error {
	_, n, body, ok := f.element(0)
	if h := f.bytes(body, n); !ok || h == nil || !bytes.Contains(h, []byte("webm")) && !bytes.Contains(h, []byte("matroska")) {
		return ErrBroken
	}
	id, n, p, ok := f.element(body + n)
	if !ok || id != idSegment {
		return ErrBroken
	}
	end := f.size
	if n >= 0 && p+n < end {
		end = p + n
	}
	scale, length, cues, cluster, inside := int64(1000000), false, false, int64(0), false
	f.scale = 1000
	for steps := 0; p < end && steps < 2*MaxPackets; steps++ {
		id, n, body, ok := f.element(p)
		if !ok {
			f.Damaged = true
			break
		}
		if n < 0 && id != idCluster {
			f.Damaged = true
			break
		}
		if n >= 0 && body+n > f.size {
			f.Damaged = true
			if id != idCluster {
				break
			}
		}
		switch id {
		case idInfo:
			for q, stop := body, body+n; q < stop; {
				i, m, b, ok := f.element(q)
				if !ok || m < 0 || m > 1<<20 {
					break
				}
				if v := f.bytes(b, m); i == 0x2AD7B1 && v != nil {
					scale = number(v)
				} else if i == 0x4489 {
					length = true
				}
				q = b + m
			}
			if scale < 1000 || scale > 1e9 {
				return ErrBroken
			}
		case idTracks:
			for q, stop := body, body+n; q < stop && f.head == nil; {
				i, m, b, ok := f.element(q)
				if !ok || m < 0 {
					break
				}
				if entry := f.bytes(b, m); i == 0xAE && entry != nil {
					if t, no := trackKind(entry); t == 2 && no > 0 && no < 127 {
						f.head, f.track = entry, byte(no)
					}
				}
				q = b + m
			}
		case idCues:
			cues = true
		case idCluster:
			inside, cluster = true, 0
			p = body // go through its parts one by one
			continue
		case 0xE7:
			if v := f.bytes(body, min(n, 8)); inside && v != nil {
				cluster = number(v)
			}
		case 0xA3:
			if inside {
				if err := f.block(body, n, cluster, scale); err != nil {
					return err
				}
			}
		case 0xA0:
			for q, stop := body, body+n; q < stop && inside; {
				i, m, b, ok := f.element(q)
				if !ok || m < 0 {
					break
				}
				if i == 0xA1 {
					if err := f.block(b, m, cluster, scale); err != nil {
						return err
					}
				}
				q = b + m
			}
		}
		p = body + n
	}
	if f.head == nil || len(f.packets) == 0 {
		return ErrBroken
	}
	if first := f.packets[0].at; first > 0 {
		for i := range f.packets {
			f.packets[i].at -= first
		}
	}
	for i := 1; i < len(f.packets); i++ {
		if f.packets[i].at < f.packets[i-1].at {
			f.packets[i].at = f.packets[i-1].at
		}
	}
	last := len(f.packets) - 1
	f.end = f.packets[last].at + 20
	if last > 0 {
		f.end = f.packets[last].at + max(1, min(1000, f.packets[last].at-f.packets[last-1].at))
	}
	f.Rewrite = !cues || !length || f.Damaged
	return nil
}

func trackKind(b []byte) (kind, no int64) {
	e := &File{r: bytes.NewReader(b), size: int64(len(b))}
	for p := int64(0); p < e.size; {
		id, n, body, ok := e.element(p)
		if !ok || n < 0 {
			break
		}
		if v := e.bytes(body, min(n, 8)); v != nil {
			switch id {
			case 0x83:
				kind = number(v)
			case 0xD7:
				no = number(v)
			}
		}
		p = body + n
	}
	return
}

func (f *File) block(p, n, cluster, scale int64) error {
	b := f.bytes(p, min(n, 4))
	if n < 5 || n > 1<<20 || len(b) < 4 {
		return nil
	}
	if b[0] != 0x80|f.track || p+n > f.size {
		return nil
	}
	at := cluster + int64(int16(binary.BigEndian.Uint16(b[1:])))
	if at < 0 || at > math.MaxInt64/scale/4 {
		return nil
	}
	if at = at * scale / 1000000; at > MaxMs*4 {
		return nil
	}
	return f.add(packet{off: p + 4, size: int32(n - 4), flag: b[3] & 0x06, at: at})
}

func elem(id uint32, body []byte) []byte {
	out := []byte{}
	for s := 24; s >= 0; s -= 8 {
		if v := byte(id >> s); v != 0 || len(out) > 0 {
			out = append(out, v)
		}
	}
	return append(binary.BigEndian.AppendUint64(out, 1<<56|uint64(len(body))), body...)
}

func u64(n int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(n)) }

func join(bs ...[]byte) []byte { return bytes.Join(bs, nil) }

// writeWebM writes a complete file with length and index, so that players can jump.
func (f *File) writeWebM(w io.Writer, ps []packet) error {
	type group struct {
		from, to int
		size     int64
	}
	groups := []group{}
	for i, p := range ps {
		if len(groups) == 0 || p.at-ps[groups[len(groups)-1].from].at >= 5000 {
			groups = append(groups, group{from: i, size: 1 + 8 + 8})
		}
		g := &groups[len(groups)-1]
		g.to, g.size = i+1, g.size+1+4+4+int64(p.size)
	}
	base := ps[0].at
	head := elem(0x1A45DFA3, join(elem(0x4286, []byte{1}), elem(0x42F7, []byte{1}), elem(0x42F2, []byte{4}), elem(0x42F3, []byte{8}), elem(0x4282, []byte("webm")), elem(0x4287, []byte{4}), elem(0x4285, []byte{2})))
	info := elem(idInfo, join(elem(0x2AD7B1, []byte{0x0f, 0x42, 0x40}), elem(0x4489, u64(int64(math.Float64bits(float64(f.stop(ps)-base))))), elem(0x4D80, []byte("media")), elem(0x5741, []byte("media"))))
	tracks := elem(idTracks, elem(0xAE, f.head))
	cue := func(at, pos int64) []byte {
		return elem(0xBB, join(elem(0xB3, u64(at)), elem(0xB7, join(elem(0xF7, []byte{f.track}), elem(0xF1, u64(pos))))))
	}
	pos := int64(len(info)+len(tracks)+12) + int64(len(cue(0, 0))*len(groups))
	cues := []byte{}
	for _, g := range groups {
		cues = append(cues, cue(ps[g.from].at-base, pos)...)
		pos += 12 + g.size
	}
	size := func(id uint32, n int64) []byte {
		return binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint32(nil, id), 1<<56|uint64(n))
	}
	if _, err := w.Write(join(head, size(idSegment, pos), info, tracks, elem(idCues, cues))); err != nil {
		return err
	}
	for _, g := range groups {
		start := ps[g.from].at
		if _, err := w.Write(join(size(idCluster, g.size), elem(0xE7, u64(start-base)))); err != nil {
			return err
		}
		for _, p := range ps[g.from:g.to] {
			h := []byte{0xA3}
			h = binary.BigEndian.AppendUint32(h, 1<<28|uint32(p.size+4))
			h = append(h, 0x80|f.track)
			h = binary.BigEndian.AppendUint16(h, uint16(p.at-start))
			if _, err := w.Write(append(h, 0x80|p.flag)); err != nil {
				return err
			}
			if err := f.copy(w, p); err != nil {
				return err
			}
		}
	}
	return nil
}

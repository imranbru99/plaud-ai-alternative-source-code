package media

import (
	"bufio"
	"encoding/binary"
	"io"
	"math"
)

type wavInfo struct {
	off, frames            int64
	rate, ch, bits, format int
}

func (w wavInfo) block() int64 { return int64(w.ch * w.bits / 8) }

// step is how many frames become one when a piece is written for speech recognition.
func (w wavInfo) step() int { return max(1, w.rate/16000) }

func (f *File) openWAV() error {
	h := make([]byte, 40)
	for p, n := int64(12), 0; n < 1000; n++ {
		if _, err := f.r.ReadAt(h[:8], p); err != nil {
			return ErrBroken
		}
		size := int64(binary.LittleEndian.Uint32(h[4:]))
		p += 8
		switch string(h[:4]) {
		case "fmt ":
			k := min(size, 40)
			if k < 16 {
				return ErrBroken
			}
			if _, err := f.r.ReadAt(h[:k], p); err != nil {
				return ErrBroken
			}
			w := wavInfo{format: int(binary.LittleEndian.Uint16(h)), ch: int(binary.LittleEndian.Uint16(h[2:])), rate: int(binary.LittleEndian.Uint32(h[4:])), bits: int(binary.LittleEndian.Uint16(h[14:]))}
			if w.format == 0xfffe && k >= 26 {
				w.format = int(binary.LittleEndian.Uint16(h[24:]))
			}
			whole := w.format == 1 && (w.bits == 8 || w.bits == 16 || w.bits == 24 || w.bits == 32)
			if !(whole || w.format == 3 && w.bits == 32) || w.ch < 1 || w.ch > 8 || w.rate < 8000 || w.rate > 192000 {
				return ErrBroken
			}
			f.wav = w
		case "data":
			if f.wav.rate == 0 {
				return ErrBroken
			}
			left := f.size - p
			if size == 0 || size > left { // recorders that were cut off leave 0 or the maximum
				f.Damaged = size != 0 && size < 0xfffff000
				size = left
			}
			f.wav.off, f.wav.frames = p, size/f.wav.block()
			f.Ms = f.wav.frames * 1000 / int64(f.wav.rate)
			return nil
		}
		p += size + size%2
	}
	return ErrBroken
}

// frames calls fn with the loudness of every frame, all channels mixed, from -1 to 1.
func (f *File) frames(from, to int64, fn func(float64)) error {
	w := f.wav
	from, to = max(0, min(from, w.frames)), max(0, min(to, w.frames))
	r := bufio.NewReaderSize(io.NewSectionReader(f.r, w.off+from*w.block(), (to-from)*w.block()), 1<<18)
	b := make([]byte, w.block())
	n := w.bits / 8
	for range to - from {
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		sum := 0.0
		for c := range w.ch {
			s := b[c*n:]
			switch {
			case w.format == 3:
				v := float64(math.Float32frombits(binary.LittleEndian.Uint32(s)))
				if v == v {
					sum += max(-1, min(1, v))
				}
			case n == 1:
				sum += (float64(s[0]) - 128) / 128
			case n == 2:
				sum += float64(int16(binary.LittleEndian.Uint16(s))) / 32768
			case n == 3:
				sum += float64(int32(uint32(s[0])<<8|uint32(s[1])<<16|uint32(s[2])<<24)) / (1 << 31)
			default:
				sum += float64(int32(binary.LittleEndian.Uint32(s))) / (1 << 31)
			}
		}
		fn(sum / float64(w.ch))
	}
	return nil
}

func wavHead(rate, bytes int) []byte {
	h := make([]byte, 0, 44)
	h = append(h, "RIFF"...)
	h = binary.LittleEndian.AppendUint32(h, uint32(36+bytes))
	h = append(h, "WAVEfmt "...)
	h = binary.LittleEndian.AppendUint32(h, 16)
	h = binary.LittleEndian.AppendUint16(h, 1)
	h = binary.LittleEndian.AppendUint16(h, 1)
	h = binary.LittleEndian.AppendUint32(h, uint32(rate))
	h = binary.LittleEndian.AppendUint32(h, uint32(rate*2))
	h = binary.LittleEndian.AppendUint16(h, 2)
	h = binary.LittleEndian.AppendUint16(h, 16)
	h = append(h, "data"...)
	return binary.LittleEndian.AppendUint32(h, uint32(bytes))
}

// cutWAV writes one channel with 16 bits. High sample rates are reduced, which speech recognition does anyway.
func (f *File) cutWAV(w io.Writer, from, to int64) error {
	step, rate := int64(f.wav.step()), int64(f.wav.rate)
	a, b := max(0, from)*rate/1000, min(max(0, to)*rate/1000, f.wav.frames)
	n := (b - a) / step
	if n <= 0 {
		return ErrEmpty
	}
	if _, err := w.Write(wavHead(int(rate/step), int(n*2))); err != nil {
		return err
	}
	var sum float64
	var k int64
	var out [2]byte
	var fail error
	err := f.frames(a, a+n*step, func(v float64) {
		sum += v
		if k++; k == step {
			binary.LittleEndian.PutUint16(out[:], uint16(int16(max(-32768, min(32767, math.Round(sum/float64(step)*32767))))))
			if _, e := w.Write(out[:]); e != nil && fail == nil {
				fail = e
			}
			sum, k = 0, 0
		}
	})
	if err != nil {
		return err
	}
	return fail
}

// Peaks returns ten loudness values from 0 to 255 for each second of a WAV file, or nil for other kinds.
func (f *File) Peaks() []byte {
	if f.Ext != "wav" {
		return nil
	}
	out, top, k, per := []byte{}, 0.0, 0, max(1, f.wav.rate/10)
	if f.frames(0, f.wav.frames, func(v float64) {
		top = max(top, math.Abs(v))
		if k++; k == per {
			out, top, k = append(out, byte(min(255, math.Round(top*255)))), 0, 0
		}
	}) != nil {
		return nil
	}
	return append(out, byte(min(255, math.Round(top*255))))
}

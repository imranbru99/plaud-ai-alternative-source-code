// Package media reads sound files without any outside program: it checks them by content,
// measures their length, cuts them into pieces and repairs recordings that a browser wrote.
// Files are untrusted. Every size and position in them is checked against the real file.
package media

import (
	"bufio"
	"errors"
	"io"
	"sort"
)

// MaxPackets keeps the index of a hostile file small.
const MaxPackets = 4 << 20

// MaxMs is the longest recording: 24 hours.
const MaxMs = 24 * 3600 * 1000

var (
	// ErrType is returned for files that are not a supported kind of sound.
	ErrType = errors.New("this is not a WAV, MP3, M4A, Ogg or WebM sound file")
	// ErrBroken is returned for files with the right start and an unusable content.
	ErrBroken = errors.New("the file is damaged and no sound can be read from it")
	// ErrEmpty is returned when no sound starts in a stretch of time.
	ErrEmpty = errors.New("there is no sound in this part")
	// ErrLong is returned for files that claim to last too long.
	ErrLong = errors.New("the recording is longer than 24 hours or has too many parts")
)

type packet struct {
	off  int64
	size int32
	flag byte
	at   int64 // start, in units of File.scale
}

// File is a checked sound file.
type File struct {
	Type    string // content type for the player and for speech services
	Ext     string
	Ms      int64
	Damaged bool // sound after some point could not be read
	Rewrite bool // the file has no index, so players cannot jump in it until it is written again

	r       io.ReaderAt
	size    int64
	scale   int64 // units per second
	end     int64 // end of the last packet in units
	packets []packet
	head    []byte // codec description, depends on the kind
	track   byte
	wav     wavInfo
	ogg     []packet // header pages
	preskip int64
}

// Open checks a file by its content.
func Open(r io.ReaderAt, size int64) (*File, error) {
	b := make([]byte, 16)
	n, _ := r.ReadAt(b, 0)
	b = b[:n]
	at := func(i int, s string) bool { return len(b) >= i+len(s) && string(b[i:i+len(s)]) == s }
	f := &File{r: r, size: size}
	var err error
	switch {
	case at(0, "RIFF") && at(8, "WAVE"):
		f.Type, f.Ext, err = "audio/wav", "wav", f.openWAV()
	case at(0, "OggS"):
		f.Type, f.Ext, err = "audio/ogg", "ogg", f.openOgg()
	case at(0, "\x1a\x45\xdf\xa3"):
		f.Type, f.Ext, err = "audio/webm", "webm", f.openWebM()
	case at(4, "ftyp"):
		f.Type, f.Ext, err = "audio/mp4", "m4a", f.openMP4()
	case at(0, "ID3") || len(b) > 3 && b[0] == 0xff && b[1]&0xe0 == 0xe0:
		f.Type, f.Ext, err = "audio/mpeg", "mp3", f.openMP3()
	default:
		return nil, ErrType
	}
	if err != nil {
		return nil, err
	}
	if f.Ext != "wav" {
		if len(f.packets) == 0 || f.scale <= 0 {
			return nil, ErrBroken
		}
		f.Ms = f.ms(f.end)
	}
	if f.Ms < 1 {
		return nil, ErrBroken
	}
	if f.Ms > MaxMs {
		return nil, ErrLong
	}
	return f, nil
}

func (f *File) ms(units int64) int64 {
	if f.Ext == "ogg" {
		units = max(0, units-f.preskip)
	}
	return units/f.scale*1000 + units%f.scale*1000/f.scale
}

// add appends a packet. It reports false when the file is not usable any further.
func (f *File) add(p packet) error {
	if p.size < 0 || p.off < 0 || p.off+int64(p.size) > f.size {
		return ErrBroken
	}
	if len(f.packets) >= MaxPackets {
		return ErrLong
	}
	f.packets = append(f.packets, p)
	return nil
}

// part returns the packets that start inside a stretch of time.
func (f *File) part(from, to int64) []packet {
	a := sort.Search(len(f.packets), func(i int) bool { return f.ms(f.packets[i].at) >= from })
	b := sort.Search(len(f.packets), func(i int) bool { return f.ms(f.packets[i].at) >= to })
	if a >= b {
		return nil
	}
	return f.packets[a:b]
}

// Cut writes the sound between two moments as a complete file of its own that starts at zero.
// It returns the moment where the piece really starts, because compressed sound can only be cut between packets.
func (f *File) Cut(w io.Writer, from, to int64) (int64, error) {
	bw := bufio.NewWriterSize(w, 1<<16)
	if f.Ext == "wav" {
		if err := f.cutWAV(bw, from, to); err != nil {
			return 0, err
		}
		return max(0, from), bw.Flush()
	}
	ps := f.part(from, to)
	if len(ps) == 0 {
		return 0, ErrEmpty
	}
	start := f.ms(ps[0].at)
	var err error
	switch f.Ext {
	case "mp3":
		for _, p := range ps {
			if err = f.copy(bw, p); err != nil {
				break
			}
		}
	case "ogg":
		err = f.writeOgg(bw, ps)
	case "webm":
		err = f.writeWebM(bw, ps)
	case "m4a":
		err = f.writeMP4(bw, ps)
	}
	if err != nil {
		return 0, err
	}
	return start, bw.Flush()
}

func (f *File) copy(w io.Writer, p packet) error {
	_, err := io.Copy(w, io.NewSectionReader(f.r, p.off, int64(p.size)))
	return err
}

// Size estimates the bytes of a piece.
func (f *File) Size(from, to int64) int64 {
	if f.Ext == "wav" {
		return (to - from) * int64(f.wav.rate/f.wav.step()) * 2 / 1000
	}
	n := int64(0)
	for _, p := range f.part(from, to) {
		n += int64(p.size) + 12
	}
	return n
}

// stop returns where a packet ends in units.
func (f *File) stop(ps []packet) int64 {
	last := ps[len(ps)-1]
	i := sort.Search(len(f.packets), func(i int) bool { return f.packets[i].off > last.off })
	if i < len(f.packets) && f.packets[i].at > last.at {
		return f.packets[i].at
	}
	return max(f.end, last.at)
}

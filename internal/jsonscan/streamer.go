package jsonscan

import "io"

// Streamer holds the buffers of a streaming scan across calls so a caller
// that scans one JSON value per line reuses its window, captures and key
// buffer rather than allocating them for every line.
type Streamer struct {
	s *streamer
}

// NewStreamer validates paths and builds a Streamer that delivers matched
// values to fn on each call to One. The same paths and fn serve every call.
func NewStreamer(paths []Path, fn func(path int, value []byte, truncated bool) bool) (*Streamer, error) {
	s, err := newStreamer(nil, paths, fn)
	if err != nil {
		return nil, err
	}
	return &Streamer{s: s}, nil
}

// One scans one top-level JSON value from r, as StreamOne does, reusing
// the Streamer's buffers.
func (st *Streamer) One(r io.Reader) (read int64, err error) {
	st.s.reset(r)
	st.s.one = true
	err = st.s.run()
	return st.s.read, err
}

func (s *streamer) reset(r io.Reader) {
	s.r = r
	s.pos, s.end = 0, 0
	s.base, s.read = 0, 0
	s.eof, s.rerr = false, nil
	s.stopped = false
	s.depth = 0
	s.objects[0] = 0
	s.taps = s.taps[:0]
	s.tapFrom = 0
	s.key = s.key[:0]
	s.keyLong = false
	s.t, s.cont = 0, 0
	for i := range s.caps {
		s.caps[i].lines.stopped = false
		s.caps[i].lines.n = 0
		s.caps[i].lines.split = false
	}
}

// Package terminal keeps a program and its terminal alive in a process of its own,
// so that the device program can be replaced while the owner works in it.
package terminal

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/open-alex/alex/internal/protocol"
)

// Spec is what a keeper is started with. It lies next to the device's records as
// long as the terminal is there.
type Spec struct {
	protocol.TerminalInfo
	Socket string   `json:"socket"`
	Args   []string `json:"args"`
	Cols   int      `json:"cols"`
	Rows   int      `json:"rows"`
}

func (s Spec) Save(path string) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err = os.WriteFile(path+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path) // whoever reads it meanwhile finds the one or the other
}

func Load(path string) (s Spec, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(raw, &s)
}

// Frames between the device program and a keeper. Another version of the program may
// be at the other end: add kinds, never change one.
const (
	Attach  = 'A' // {viewer, cols, rows}
	Detach  = 'D'
	Input   = 'I'
	Resize  = 'R' // {cols, rows}
	Ack     = 'K' // {n}
	End     = 'X'
	Bye     = 'B' // the end of the program is on record, the keeper can go
	Started = 'S' // {viewer, replay}
	Output  = 'O'
	Ended   = 'E' // {code, cut}
	Front   = 'F' // {name} the program in front has changed, empty for the shell itself
)

type Note struct {
	Viewer string `json:"viewer,omitempty"`
	Name   string `json:"name,omitempty"`
	Cols   int    `json:"cols,omitempty"`
	Rows   int    `json:"rows,omitempty"`
	N      int64  `json:"n,omitempty"`
	Code   int    `json:"code,omitempty"`
	Cut    bool   `json:"cut,omitempty"`
}

const maxFrame = 1 << 20

func Write(w io.Writer, kind byte, body []byte) error {
	head := make([]byte, 5, 5+len(body))
	head[0] = kind
	binary.BigEndian.PutUint32(head[1:], uint32(len(body))) // #nosec G115 -- frames are small
	_, err := w.Write(append(head, body...))
	return err
}

func Tell(w io.Writer, kind byte, n Note) error {
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return Write(w, kind, raw)
}

func Read(r io.Reader) (kind byte, body []byte, err error) {
	var head [5]byte
	if _, err = io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	size := binary.BigEndian.Uint32(head[1:])
	if size > maxFrame {
		return 0, nil, fmt.Errorf("terminal frame of %d bytes", size)
	}
	body = make([]byte, size)
	_, err = io.ReadFull(r, body)
	return head[0], body, err
}

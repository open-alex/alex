package store

import (
	"cmp"
	"slices"

	"github.com/open-alex/alex/internal/protocol"
)

// Several conversations may change the same files, one after another, before anything is
// committed. Each record says what was in a file before its own turns wrote to it, and
// after them. So it is known whose each part of it is.

// next is what the turns of another change have made of a file that was like that.
func next(others []*Uncommitted, name, was string) string {
	for _, u := range others {
		if now := u.Marks[name]; was != "" && u.Theirs[name] == was && now != was {
			return now
		}
	}
	return ""
}

// leads tells whether nothing but such turns has made one of the other, or nothing at all.
func leads(others []*Uncommitted, name, from, to string) bool {
	for range len(others) + 1 {
		if from == to || from == "" {
			return from != ""
		}
		from = next(others, name, from)
	}
	return false
}

// WrittenOver is what turns of others have made since of the files of a change.
func (u *Uncommitted) WrittenOver(others []*Uncommitted) map[string]string {
	over := map[string]string{}
	for _, name := range union(u.Files, u.Agreed) {
		for now, n := next(others, name, u.Marks[name]), 0; now != "" && n < len(others); now, n = next(others, name, now), n+1 {
			over[name] = now
		}
	}
	return over
}

// writtenOver tells whether they have, and nobody else.
func (u *Uncommitted) writtenOver(f *protocol.ProjectFiles, others []*Uncommitted) (over bool) {
	for _, name := range within(union(u.Files, u.Agreed), f.Left) {
		if seen, now := u.Marks[name], f.LeftAs[name]; seen != now {
			if over = leads(others, name, seen, now); !over {
				return false
			}
		}
	}
	return over
}

// clean is the mark of a file in which nothing was left to commit.
const clean = "clean"

// Note takes down what is in the files right now, and tells whether that is something
// else than when they were last seen. Whatever is in them later is not of the change.
func (u *Uncommitted) Note(tree string, f *protocol.ProjectFiles) (other bool) {
	marks := map[string]string{}
	for _, name := range union(u.Files, u.Agreed) {
		marks[name] = cmp.Or(f.LeftAs[name], clean)
		other = other || marks[name] != u.Marks[name]
	}
	u.Marks, u.Change.After = marks, tree
	return other
}

// ComesAfter tells whether all that this change has to ask about is the work of others
// that goes on by itself. Once that is committed there is nothing left to ask.
func (u *Uncommitted) ComesAfter(others []*Uncommitted) bool {
	return !u.Change.DirtyStart && u.comesAfter(others, nil)
}

func (u *Uncommitted) comesAfter(others, asking []*Uncommitted) bool {
	if len(u.Ask) == 0 || slices.Contains(asking, u) { // they wait for each other
		return false
	}
	asking = append(slices.Clone(asking), u)
	return !slices.ContainsFunc(u.Ask, func(name string) bool {
		return u.Doubts[name] != DoubtFound || !slices.ContainsFunc(others, func(v *Uncommitted) bool {
			return v.GoesOn() && slices.Contains(v.Files, name) && v.Marks[name] != "" && v.Marks[name] == u.Theirs[name] && (v.Hold == "" || v.comesAfter(others, asking) || v.freed(slices.Concat(others, asking)))
		})
	})
}

// freed tells whether what a change waited for is not there any more. It is looked at
// again as soon as nobody is at work there, and goes on or asks then.
func (u *Uncommitted) freed(others []*Uncommitted) bool {
	return u.Hold == HoldAfter && !slices.ContainsFunc(u.Ask, func(name string) bool {
		return slices.ContainsFunc(others, func(v *Uncommitted) bool { return v != u && v.Marks[name] != "" && v.Marks[name] == u.Theirs[name] })
	})
}

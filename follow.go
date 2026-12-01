package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

const followInterval = 100 * time.Millisecond
const followRecordLimit = 1 << 20

// inboxFollower owns its offsets only in memory. It never acknowledges a
// message or consults or changes the cursor used by one-shot check.
type inboxFollower struct {
	file    *os.File
	offset  int64
	anchor  []byte // recent bytes before offset, to detect truncate-and-regrow
	partial []byte
	skip    bool // discard a record that had already started before follow
}

func followInbox(ctx context.Context, path string, out io.Writer) error {
	var f inboxFollower
	defer f.close()
	ticker := time.NewTicker(followInterval)
	defer ticker.Stop()
	for initial := true; ctx.Err() == nil; initial = false {
		if err := f.step(ctx, path, out, initial); err != nil {
			return fmt.Errorf("follow inbox %q: %w", path, err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}

func (f *inboxFollower) close() {
	if f.file != nil {
		_ = f.file.Close()
	}
}

func (f *inboxFollower) step(ctx context.Context, path string, out io.Writer, initial bool) error {
	info, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if f.file != nil {
		old, err := f.file.Stat()
		if err != nil {
			return err
		}
		if err := f.drain(ctx, out, old.Size()); err != nil {
			return err
		}
		// Drain the old descriptor before switching. While the path is absent,
		// keep following the descriptor in case the writer still has it open.
		if info == nil || os.SameFile(old, info) {
			return nil
		}
		f.close()
		*f = inboxFollower{}
	}
	if info == nil || ctx.Err() != nil {
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("inbox is not a regular file")
	}
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil // name disappeared after Stat; retry next tick
	}
	if err != nil {
		return err
	}
	f.file = file
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if initial && os.SameFile(info, opened) {
		// Start at the size observed when we began, not at a persisted cursor.
		f.offset = info.Size()
		if f.offset > 0 {
			f.anchor = make([]byte, min(f.offset, 64))
			if _, err := file.ReadAt(f.anchor, f.offset-int64(len(f.anchor))); err == nil {
				f.skip = f.anchor[len(f.anchor)-1] != '\n'
			} else if err == io.EOF {
				f.reset() // the file was truncated while opening
			} else {
				return err
			}
		}
	}
	return f.drain(ctx, out, opened.Size())
}

func (f *inboxFollower) reset() {
	f.offset, f.anchor, f.partial, f.skip = 0, nil, nil, false
}

func (f *inboxFollower) drain(ctx context.Context, out io.Writer, size int64) error {
	if size < f.offset {
		f.reset()
	} else if len(f.anchor) != 0 {
		var actual [64]byte
		prior := actual[:len(f.anchor)]
		_, err := f.file.ReadAt(prior, f.offset-int64(len(prior)))
		if err != nil && err != io.EOF {
			return err
		}
		if err == io.EOF || !bytes.Equal(prior, f.anchor) {
			f.reset()
		}
	}
	var buf [32 << 10]byte
	for f.offset < size && ctx.Err() == nil {
		n, err := f.file.ReadAt(buf[:min(int64(len(buf)), size-f.offset)], f.offset)
		data := buf[:n]
		f.offset += int64(n)
		if n > 0 {
			// The anchor never needs more than the latest block's last 64 bytes.
			f.anchor = append(f.anchor[:0], data[max(0, n-64):]...)
			if err := f.consume(ctx, out, data); err != nil {
				return err
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (f *inboxFollower) consume(ctx context.Context, out io.Writer, data []byte) error {
	for len(data) > 0 && ctx.Err() == nil {
		line, rest, complete := bytes.Cut(data, []byte{'\n'})
		data = rest
		if !f.skip {
			if len(f.partial)+len(line) > followRecordLimit {
				return fmt.Errorf("inbox record exceeds %d bytes", followRecordLimit)
			}
			f.partial = append(f.partial, line...)
			if complete {
				record := bytes.TrimSpace(f.partial)
				if len(record) != 0 {
					if record[0] != '{' || !json.Valid(record) {
						return fmt.Errorf("malformed JSON object in inbox")
					}
					// Write directly, once per complete record; keep unknown fields
					// such as extensions added by a newer listener.
					if _, err := out.Write(append(record, '\n')); err != nil {
						return err
					}
				}
				f.partial = f.partial[:0]
			}
		}
		if complete {
			f.skip = false
		}
	}
	return nil
}

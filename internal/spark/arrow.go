package spark

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
)

// Results come in Arrow's format, from a place where people's code runs. The usual
// library believes what the data says about its own size, so a few hundred bytes can
// end the whole server. Every result here has only columns of text. So this reads just
// that, and makes room only for what is really there.
//
// https://arrow.apache.org/docs/format/Columnar.html describes the format. What it says
// about itself is in https://flatbuffers.dev/internals/.

var errInvalid = errors.New("Spark sent an invalid result")

// These are in Arrow's Message.fbs.
const (
	isSchema = 1
	isRows   = 3
)

// flat is a FlatBuffer. Each of its methods fails for what lies outside.
type flat []byte

func (f flat) at(pos, size int) ([]byte, bool) {
	if pos < 0 || size < 0 || pos > len(f) || size > len(f)-pos {
		return nil, false
	}
	return f[pos : pos+size], true
}

func (f flat) u16(pos int) (int, bool) {
	b, ok := f.at(pos, 2)
	if !ok {
		return 0, false
	}
	return int(binary.LittleEndian.Uint16(b)), true
}

func (f flat) i32(pos int) (int, bool) {
	b, ok := f.at(pos, 4)
	if !ok {
		return 0, false
	}
	return int(int32(binary.LittleEndian.Uint32(b))), true
}

// size reads a number that must fit where sizes are used.
func (f flat) size(pos int) (int, bool) {
	b, ok := f.at(pos, 8)
	if !ok {
		return 0, false
	}
	n := binary.LittleEndian.Uint64(b)
	return int(n), n <= math.MaxInt32
}

// follow gives the place that the offset at pos points to.
func (f flat) follow(pos int) (int, bool) {
	n, ok := f.i32(pos)
	return pos + n, ok && n > 0
}

// field gives the place of a table's field, or 0 if the table doesn't have it.
func (f flat) field(table, number int) (int, bool) {
	back, ok := f.i32(table)
	if !ok {
		return 0, false
	}
	list := table - back
	size, ok := f.u16(list)
	if !ok {
		return 0, false
	}
	if 4+2*number+2 > size {
		return 0, true
	}
	n, ok := f.u16(list + 4 + 2*number)
	if !ok || n == 0 {
		return 0, ok
	}
	return table + n, true
}

// list gives where a list of a table starts, if it has exactly count entries.
func (f flat) list(table, number, count int) (int, bool) {
	at, ok := f.field(table, number)
	if !ok || at == 0 {
		return 0, false
	}
	at, ok = f.follow(at)
	if !ok {
		return 0, false
	}
	n, ok := f.i32(at)
	return at + 4, ok && n == count
}

// read adds the rows of one message.
func (r *reader) read(data []byte) error {
	for first := true; ; first = false {
		if len(data) == 0 && !first {
			return nil
		}
		if len(data) < 8 || binary.LittleEndian.Uint32(data) != math.MaxUint32 {
			return errInvalid
		}
		size := int(int32(binary.LittleEndian.Uint32(data[4:])))
		if data = data[8:]; size == 0 && !first {
			return nil // the end
		}
		if size <= 0 || size > len(data) {
			return errInvalid
		}
		about := flat(data[:size])
		data = data[size:]
		kind, header, length, ok := about.message()
		if !ok || length > len(data) || first != (kind == isSchema) || !first && kind != isRows {
			return errInvalid
		}
		if !first {
			if err := r.batch(about, header, data[:length]); err != nil {
				return err
			}
		}
		data = data[length:]
	}
}

// message reads what comes next: its kind, where that is described, and how much
// data follows.
func (f flat) message() (kind, header, length int, ok bool) {
	table, ok := f.follow(0)
	if !ok {
		return 0, 0, 0, false
	}
	at, ok := f.field(table, 1)
	if !ok || at == 0 {
		return 0, 0, 0, false
	}
	b, ok := f.at(at, 1)
	if !ok {
		return 0, 0, 0, false
	}
	kind = int(b[0])
	if at, ok = f.field(table, 2); !ok || at == 0 {
		return 0, 0, 0, false
	}
	if header, ok = f.follow(at); !ok {
		return 0, 0, 0, false
	}
	if at, ok = f.field(table, 3); ok && at != 0 {
		length, ok = f.size(at)
	}
	return kind, header, length, ok
}

// texts is one column.
type texts struct{ valid, ends, values []byte }

func (t texts) value(row int) (value []byte, null, ok bool) {
	if len(t.valid) > 0 && t.valid[row/8]>>(row%8)&1 == 0 {
		return nil, true, true
	}
	from, to := binary.LittleEndian.Uint32(t.ends[4*row:]), binary.LittleEndian.Uint32(t.ends[4*row+4:])
	if from > to || uint64(to) > uint64(len(t.values)) {
		return nil, false, false
	}
	return t.values[from:to], false, true
}

func (r *reader) batch(about flat, table int, body []byte) error {
	rows := 0
	at, ok := about.field(table, 0)
	if ok && at != 0 {
		rows, ok = about.size(at)
	}
	if !ok {
		return errInvalid
	}
	// Spark compresses only if it is told to.
	if at, ok := about.field(table, 3); !ok || at != 0 {
		return errInvalid
	}
	nodes, ok := about.list(table, 1, r.columns)
	if !ok {
		return errors.New("Spark sent a result with other columns than it said")
	}
	buffers, ok := about.list(table, 2, 3*r.columns)
	if !ok {
		return errors.New("Spark sent something else than text")
	}
	if rows == 0 {
		return nil
	}
	// This many are counted before there is room made for them.
	if r.columns > (r.bytes-r.used)/8/rows {
		return ErrTooLarge
	}
	r.used += 8 * r.columns * rows
	all := make([]texts, r.columns)
	for i := range all {
		if n, ok := about.size(nodes + 16*i); !ok || n != rows {
			return errInvalid
		}
		var parts [3][]byte
		for j := range parts {
			from, ok := about.size(buffers + 16*(3*i+j))
			size, fits := about.size(buffers + 16*(3*i+j) + 8)
			if !ok || !fits {
				return errInvalid
			}
			if parts[j], ok = flat(body).at(from, size); !ok {
				return errInvalid
			}
		}
		all[i] = texts{parts[0], parts[1], parts[2]}
		if len(all[i].valid) > 0 && len(all[i].valid) < (rows+7)/8 || len(all[i].ends) < 4*(rows+1) {
			return errInvalid
		}
	}
	for i := range rows {
		row := make([]*string, r.columns)
		for j, t := range all {
			value, null, ok := t.value(i)
			if !ok {
				return errInvalid
			}
			if null {
				continue
			}
			if r.used += len(value); r.used > r.bytes {
				return ErrTooLarge
			}
			row[j] = new(strings.ToValidUTF8(string(value), "\uFFFD"))
		}
		r.rows = append(r.rows, row)
	}
	return nil
}

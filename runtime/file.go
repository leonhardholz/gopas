package runtime

import (
	"bufio"
	"encoding/binary"
	"io"
	"math"
	"reflect"
	"strconv"
	"unsafe"
)

// File is a Pascal file of T. The buffer variable is Buf.
// A defined Pascal file type embeds File so each file type stays distinct.
// Components are stored in a disk file. Reads and writes are buffered.
//
// The encoding is local to this package. encoding/gob cannot store the
// unexported fields of a Pascal record, whose names stay lower case.
type File[T any] struct {
	Buf   T
	name  string
	store *store
	br    *bufio.Reader
	eof   bool
}

// Close ends the use of a local file when its routine ends.
func (f *File[T]) Close() { release(f.store) }

// Bind records the external name of a program parameter.
func (f *File[T]) Bind(name string) { f.name = name }

// Rewrite empties the file and leaves eof true.
func (f *File[T]) Rewrite() {
	f.open(true)
	f.br = nil
	f.eof = true
}

// Reset positions the file at its first component and loads the buffer.
func (f *File[T]) Reset() {
	f.br = nil
	if f.store == nil {
		if f.name == "" {
			f.eof = true
			return
		}
		f.open(false)
	}
	f.store.flush()
	if _, err := f.store.f.Seek(0, io.SeekStart); err != nil {
		panic(err)
	}
	f.br = bufio.NewReader(f.store.f)
	f.load()
}

// Get advances to the next component.
func (f *File[T]) Get() {
	if f.eof {
		panic("get past eof")
	}
	if f.br == nil {
		panic("get past eof")
	}
	f.load()
}

func (f *File[T]) load() {
	var v T
	var err error
	if unsafe.Sizeof(v) == 0 {
		_, err = f.br.ReadByte()
	} else {
		err = readVal(f.br, reflect.ValueOf(&v).Elem())
	}
	if err == io.EOF {
		f.eof = true
		return
	}
	if err != nil {
		panic(err)
	}
	f.Buf = v
	f.eof = false
}

// Put appends the buffer. Only Rewrite opens the file for writing.
func (f *File[T]) Put() {
	if !f.eof {
		panic("put when not eof")
	}
	if f.store == nil || f.store.bw == nil {
		panic("write to a file without rewrite")
	}
	if unsafe.Sizeof(f.Buf) == 0 {
		// An empty record needs a byte, or the file would have no end.
		must(f.store.bw.WriteByte(0))
	} else if err := writeVal(f.store.bw, reflect.ValueOf(&f.Buf).Elem()); err != nil {
		panic(err)
	}
	f.eof = true
}

func (f *File[T]) open(trunc bool) {
	f.store = openStore(f.store, f.name, trunc, "")
}

// Eof reports whether the file is positioned at the end.
func (f *File[T]) Eof() bool { return f.eof }

// Read returns the current component and advances.
func (f *File[T]) Read() T {
	v := f.Buf
	f.Get()
	return v
}

// Write assigns v to the buffer and appends it.
func (f *File[T]) Write(v T) {
	f.Buf = v
	f.Put()
}

// structField is a settable view of field i. reflect refuses to set an
// unexported field even from the package that declared it, so the field
// is addressed by its offset instead.
func structField(v reflect.Value, i int) reflect.Value {
	f := v.Type().Field(i)
	p := unsafe.Add(unsafe.Pointer(v.UnsafeAddr()), f.Offset)
	return reflect.NewAt(f.Type, p).Elem()
}

// size is the number of bytes of v in a file. A character is one byte, as in
// the files of other programs. A number takes eight bytes on every machine.
func size(v reflect.Value) int {
	if k := v.Kind(); k == reflect.Uint8 || k == reflect.Bool {
		return 1
	}
	return 8
}

func writeVal(w io.Writer, v reflect.Value) error {
	var n uint64
	switch k := v.Kind(); {
	case k == reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if err := writeVal(w, v.Index(i)); err != nil {
				return err
			}
		}
		return nil
	case k == reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if err := writeVal(w, structField(v, i)); err != nil {
				return err
			}
		}
		return nil
	case k == reflect.Bool:
		if v.Bool() {
			n = 1
		}
	case k == reflect.Float64:
		n = math.Float64bits(v.Float())
	case k == reflect.Pointer:
		// A pointer component is the identifying value, not a copy of the
		// variable it denotes. The same address is restored on read.
		n = uint64(v.Pointer())
	case v.CanInt():
		n = uint64(v.Int())
	default:
		n = v.Uint()
	}
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], n)
	_, err := w.Write(b[:size(v)])
	return err
}

func readVal(r io.Reader, v reflect.Value) error {
	switch v.Kind() {
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if err := readVal(r, v.Index(i)); err != nil {
				return err
			}
		}
		return nil
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if err := readVal(r, structField(v, i)); err != nil {
				return err
			}
		}
		return nil
	}
	var b [8]byte
	if _, err := io.ReadFull(r, b[:size(v)]); err != nil {
		return err
	}
	n := binary.LittleEndian.Uint64(b[:])
	switch k := v.Kind(); {
	case k == reflect.Bool:
		v.SetBool(n != 0)
	case k == reflect.Float64:
		v.SetFloat(math.Float64frombits(n))
	case k == reflect.Pointer:
		// The address was stored as an integer. Copy it into a pointer
		// word; a uintptr-to-Pointer conversion is not a valid restore.
		var p unsafe.Pointer
		*(*uintptr)(unsafe.Pointer(&p)) = uintptr(n)
		v.Set(reflect.NewAt(v.Type().Elem(), p))
	case v.CanInt():
		if v.OverflowInt(int64(n)) {
			// The file can come from a machine with larger integers.
			panic(strconv.FormatInt(int64(n), 10) + " in the file is too large for an integer")
		}
		v.SetInt(int64(n))
	default:
		v.SetUint(n)
	}
	return nil
}

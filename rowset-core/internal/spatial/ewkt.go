// Package spatial reads the binary form PostGIS stores shapes in (EWKB) and
// writes it as text (EWKT), which PostGIS reads back into the same shape.
package spatial

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"strconv"
)

// EWKB marks the dimensions and the spatial reference in the type's high bits.
const (
	flagZ    = 0x80000000
	flagM    = 0x40000000
	flagSRID = 0x20000000
)

// maxDepth bounds collections inside collections, which a crafted value could
// otherwise nest until the stack runs out.
const maxDepth = 32

var (
	errMalformed = errors.New("not a well-formed EWKB value")
	names        = map[uint32]string{
		1: "POINT", 2: "LINESTRING", 3: "POLYGON", 4: "MULTIPOINT", 5: "MULTILINESTRING", 6: "MULTIPOLYGON", 7: "GEOMETRYCOLLECTION",
		8: "CIRCULARSTRING", 9: "COMPOUNDCURVE", 10: "CURVEPOLYGON", 11: "MULTICURVE", 12: "MULTISURFACE", 15: "POLYHEDRALSURFACE", 16: "TIN", 17: "TRIANGLE",
	}
)

// Text is a shape written as EWKT.
type Text struct {
	// EWKT is the whole shape, or its first bytes when Shortened is set.
	EWKT      string
	Points    int
	Shortened bool
}

// FromHex writes a hex EWKB value, the form PostGIS sends a geometry or
// geography in, as EWKT. At most limit bytes are written, 0 for all of them;
// the points past the limit are counted but never formatted, so a very large
// shape costs little more than a small one.
func FromHex(value string, limit int) (Text, error) {
	data, err := hex.DecodeString(value)
	if err != nil {
		return Text{}, errMalformed
	}
	reader := &reader{data: data, limit: limit}
	if err := reader.shape(0, true, true); err != nil {
		return Text{}, err
	}
	if len(reader.data) != 0 {
		return Text{}, errMalformed
	}
	return Text{EWKT: string(reader.out), Points: reader.points, Shortened: reader.full()}, nil
}

type reader struct {
	data   []byte
	out    []byte
	limit  int
	points int
}

func (r *reader) full() bool { return r.limit > 0 && len(r.out) >= r.limit }

func (r *reader) write(text string) {
	if !r.full() {
		r.out = append(r.out, text...)
	}
}

func (r *reader) uint32(order binary.ByteOrder) (uint32, error) {
	if len(r.data) < 4 {
		return 0, errMalformed
	}
	value := order.Uint32(r.data)
	r.data = r.data[4:]
	return value, nil
}

// shape reads one shape. named is false for the members that WKT writes
// without their type, such as the polygons of a MULTIPOLYGON.
func (r *reader) shape(depth int, named, outermost bool) error {
	if depth > maxDepth || len(r.data) < 1 || r.data[0] > 1 {
		return errMalformed
	}
	order := binary.ByteOrder(binary.BigEndian)
	if r.data[0] == 1 {
		order = binary.LittleEndian
	}
	r.data = r.data[1:]
	header, err := r.uint32(order)
	if err != nil {
		return err
	}
	kind := header &^ (flagZ | flagM | flagSRID)
	name, known := names[kind]
	if !known {
		return errMalformed
	}
	if header&flagSRID != 0 {
		srid, err := r.uint32(order)
		if err != nil {
			return err
		}
		if outermost {
			r.write("SRID=" + strconv.FormatUint(uint64(srid), 10) + ";")
		}
	}
	dimensions := 2
	if header&flagZ != 0 {
		dimensions++
	}
	if header&flagM != 0 {
		dimensions++
		// POINT(1 2 3) has a Z; only an M without a Z needs naming.
		if dimensions == 3 {
			name += "M"
		}
	}
	if named {
		r.write(name)
	}
	switch kind {
	case 1:
		return r.point(order, dimensions)
	case 2, 8:
		return r.list(order, dimensions*8, func() error { return r.coordinates(order, dimensions) })
	case 3, 17:
		return r.list(order, 4, func() error {
			return r.list(order, dimensions*8, func() error { return r.coordinates(order, dimensions) })
		})
	default:
		return r.list(order, 5, func() error {
			member := uint32(0)
			if len(r.data) >= 5 {
				memberOrder := binary.ByteOrder(binary.BigEndian)
				if r.data[0] == 1 {
					memberOrder = binary.LittleEndian
				}
				member = memberOrder.Uint32(r.data[1:]) &^ (flagZ | flagM | flagSRID)
			}
			plain := member == 1 || member == 2 || member == 3 || member == 17
			return r.shape(depth+1, kind == 7 || !plain, false)
		})
	}
}

// list reads a counted list. size is the least one item takes, which rejects a
// count the remaining bytes cannot hold before anything is read.
func (r *reader) list(order binary.ByteOrder, size int, item func() error) error {
	count, err := r.uint32(order)
	if err != nil {
		return err
	}
	if uint64(count)*uint64(size) > uint64(len(r.data)) {
		return errMalformed
	}
	if count == 0 {
		r.write(" EMPTY")
		return nil
	}
	r.write("(")
	for index := uint32(0); index < count; index++ {
		if index > 0 {
			r.write(",")
		}
		if err := item(); err != nil {
			return err
		}
	}
	r.write(")")
	return nil
}

// point reads a POINT; PostGIS stores an empty one as NaN coordinates.
func (r *reader) point(order binary.ByteOrder, dimensions int) error {
	if len(r.data) < dimensions*8 {
		return errMalformed
	}
	if math.IsNaN(math.Float64frombits(order.Uint64(r.data))) {
		r.data = r.data[dimensions*8:]
		r.write(" EMPTY")
		return nil
	}
	r.write("(")
	if err := r.coordinates(order, dimensions); err != nil {
		return err
	}
	r.write(")")
	return nil
}

func (r *reader) coordinates(order binary.ByteOrder, dimensions int) error {
	size := dimensions * 8
	if len(r.data) < size {
		return errMalformed
	}
	r.points++
	if !r.full() {
		for index := 0; index < dimensions; index++ {
			if index > 0 {
				r.out = append(r.out, ' ')
			}
			// The shortest text that reads back as the same number.
			r.out = appendNumber(r.out, math.Float64frombits(order.Uint64(r.data[index*8:])))
		}
	}
	r.data = r.data[size:]
	return nil
}

func appendNumber(out []byte, value float64) []byte {
	if magnitude := math.Abs(value); magnitude != 0 && (magnitude < 1e-6 || magnitude >= 1e15) {
		return strconv.AppendFloat(out, value, 'e', -1, 64)
	}
	return strconv.AppendFloat(out, value, 'f', -1, 64)
}

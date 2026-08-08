package proto

import (
	"strconv"
	"strings"

	"github.com/go-faster/errors"
)

// Serialization reference:
// https://github.com/ClickHouse/ClickHouse/blob/2038a36c2b330e33e1c0ad06b0d28fd2fd3676a9/src/DataTypes/Serializations/SerializationDynamic.h

// Dynamic serialization versions.
const (
	DynamicV1        uint64 = 1
	DynamicV2        uint64 = 2
	DynamicFlattened uint64 = 3
	DynamicV3        uint64 = 4
)

// SharedVariantType is variant that holds types exceeding max_types of Dynamic
// column. Value is binary encoded type followed by binary encoded value.
const SharedVariantType ColumnType = "SharedVariant"

// MaxDynamicTypes is maximum number of types in Dynamic column,
// one variant is always reserved for SharedVariantType.
const MaxDynamicTypes = MaxVariants - 1

// ColSharedVariant is SharedVariantType subcolumn of Dynamic.
//
// Values are not decoded yet, so only Column is implemented and the rest of
// the API is not settled.
type ColSharedVariant struct {
	data ColStr
}

// Compile-time assertions for ColSharedVariant.
var (
	_ ColInput  = (*ColSharedVariant)(nil)
	_ ColResult = (*ColSharedVariant)(nil)
	_ Column    = (*ColSharedVariant)(nil)
)

func (ColSharedVariant) Type() ColumnType {
	return SharedVariantType
}

func (c ColSharedVariant) Rows() int {
	return c.data.Rows()
}

func (c *ColSharedVariant) Reset() {
	c.data.Reset()
}

func (c ColSharedVariant) EncodeColumn(b *Buffer) {
	c.data.EncodeColumn(b)
}

func (c ColSharedVariant) WriteColumn(w *Writer) {
	c.data.WriteColumn(w)
}

func (c *ColSharedVariant) DecodeColumn(r *Reader, rows int) error {
	return c.data.DecodeColumn(r, rows)
}

// ColDynamic is Dynamic column.
//
// Types are not part of the column type, they are transferred with the data,
// so columns are provided by caller and the type list only maps them to
// variants. Type list never includes SharedVariantType, but Elements always
// have it, so discriminators of types sorting after it are shifted by one.
//
// For encoding Elements are provided by caller, they must be sorted by Type()
// and unique, with ColSharedVariant among them, as in ColVariant. On decoding
// Elements are taken from Pool to match the type list of the block, so use
// ElementDiscriminator to address them.
type ColDynamic struct {
	ColVariant

	// Types is type list of the last decoded state.
	Types ColStr

	// Pool of columns to decode into, the type owns the slice.
	//
	// Columns constructed by NewColumn are appended to it.
	Pool []Column

	// NewColumn constructs column for type missing from Pool.
	//
	// Optional, decoding fails on unknown type if not set.
	NewColumn func(t ColumnType) (Column, error)

	// Version to encode, DynamicV2 by default.
	Version uint64

	// MaxTypes is max_types parameter of column type, if set.
	MaxTypes int

	shared ColSharedVariant // used unless Pool has one
}

// Compile-time assertions for ColDynamic.
var (
	_ ColInput     = (*ColDynamic)(nil)
	_ ColResult    = (*ColDynamic)(nil)
	_ Column       = (*ColDynamic)(nil)
	_ StateEncoder = (*ColDynamic)(nil)
	_ StateDecoder = (*ColDynamic)(nil)
	_ Inferable    = (*ColDynamic)(nil)
	_ Preparable   = (*ColDynamic)(nil)
)

func (c ColDynamic) Type() ColumnType {
	if c.MaxTypes > 0 {
		return ColumnTypeDynamic.With("max_types=" + strconv.Itoa(c.MaxTypes))
	}
	return ColumnTypeDynamic
}

func (c *ColDynamic) EncodeState(b *Buffer) {
	version := c.Version
	if version == 0 {
		version = DynamicV2
	}
	b.PutUInt64(version)

	b.PutUVarInt(uint64(len(c.Elements) - 1))
	for _, v := range c.Elements {
		if v.Type() == SharedVariantType {
			continue
		}
		b.PutString(v.Type().String())
	}

	c.ColVariant.EncodeState(b)
}

func (c *ColDynamic) DecodeState(r *Reader) error {
	version, err := r.UInt64()
	if err != nil {
		return errors.Wrap(err, "version")
	}
	c.Version = version
	if version != DynamicV1 && version != DynamicV2 {
		return errors.Errorf("unsupported serialization version %d", version)
	}
	if version == DynamicV1 {
		// Legacy max_dynamic_types, actual number of types follows.
		if _, err := r.UVarInt(); err != nil {
			return errors.Wrap(err, "max types")
		}
	}

	types, err := r.UVarInt()
	if err != nil {
		return errors.Wrap(err, "types")
	}
	if types > MaxDynamicTypes {
		return errors.Errorf("%d types exceed maximum of %d", types, MaxDynamicTypes)
	}
	c.Types.Reset()
	if err := c.Types.DecodeColumn(r, int(types)); err != nil {
		return errors.Wrap(err, "type names")
	}
	if err := c.resolve(); err != nil {
		return errors.Wrap(err, "resolve")
	}

	return c.ColVariant.DecodeState(r)
}

// overlaps reports whether a and b share backing array.
//
// Both are contiguous ranges, so they overlap only if one of them starts
// within the other. Go compares pointers only for equality, so ranges are
// scanned; with unsafe pointer math it is two comparisons of bounds.
func overlaps(a, b []Column) bool {
	if a == nil || b == nil {
		return false
	}
	a, b = a[:cap(a)], b[:cap(b)]
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for i := range a {
		if &a[i] == &b[0] {
			return true
		}
	}
	for i := range b {
		if &b[i] == &a[0] {
			return true
		}
	}
	return false
}

// resolve takes columns of decoded Types from Pool, inserting
// SharedVariantType column in its sorted place.
func (c *ColDynamic) resolve() error {
	if overlaps(c.Pool, c.Elements) {
		return errors.New("Pool must not share array with Elements")
	}

	var (
		columns = c.Elements[:0]
		pool    = 0

		// Columns constructed by NewColumn are appended to Pool, so we
		// only iterate over pre existing columns
		poolSize = len(c.Pool)

		shared bool
	)

	// take returns column of type name from Pool, skipping types before it.
	// SharedVariantType falls back to the column of c.
	take := func(name ColumnType) Column {
		for pool < poolSize && c.Pool[pool].Type() < name {
			pool++
		}
		if pool < poolSize && c.Pool[pool].Type() == name {
			col := c.Pool[pool]
			pool++
			return col
		}
		if name == SharedVariantType {
			c.shared.Reset()
			return &c.shared
		}
		return nil
	}

	addnew := func(name ColumnType) error {
		if c.NewColumn == nil {
			return errors.Errorf("no column for type %q", name)
		}
		col, err := c.NewColumn(name)
		if err != nil {
			return errors.Wrapf(err, "new %q", name)
		}
		c.Pool = append(c.Pool, col)
		columns = append(columns, col)
		return nil
	}

	SortByType(c.Pool)

	for i := range c.Types.Rows() {
		name := ColumnType(c.Types.Row(i))
		if name == SharedVariantType {
			return errors.Errorf("unexpected %s in type list", SharedVariantType)
		}
		if !shared && SharedVariantType < name {
			columns = append(columns, take(SharedVariantType))
			shared = true
		}
		if col := take(name); col != nil {
			columns = append(columns, col)
			continue
		}
		if err := addnew(name); err != nil {
			return err
		}
	}
	if !shared {
		columns = append(columns, take(SharedVariantType))
	}

	c.Elements = columns

	return nil
}

func (c *ColDynamic) DecodeColumn(r *Reader, rows int) error {
	if err := c.ColVariant.DecodeColumn(r, rows); err != nil {
		return err
	}
	if c.shared.Rows() > 0 {
		return errors.Errorf("%d values in %s are not supported, provide %T to read them",
			c.shared.Rows(), SharedVariantType, &ColSharedVariant{},
		)
	}
	return nil
}

func (c *ColDynamic) Reset() {
	c.Types.Reset()
	c.ColVariant.Reset()
	for _, v := range c.Pool {
		v.Reset()
	}
}

// Prepare ensures Preparable column propagation and column order.
func (c *ColDynamic) Prepare() error {
	if len(c.Elements) > MaxVariants {
		return errors.Errorf("%d types exceed maximum of %d", len(c.Elements)-1, MaxDynamicTypes)
	}
	if _, ok := c.ElementDiscriminator(SharedVariantType); !ok {
		return errors.Errorf("no %s column, use NewDynamic", SharedVariantType)
	}
	return c.ColVariant.Prepare()
}

// Infer sets MaxTypes from column type.
func (c *ColDynamic) Infer(t ColumnType) error {
	elem := t.Elem()
	if elem == "" {
		return nil
	}
	v, ok := strings.CutPrefix(string(elem), "max_types=")
	if !ok {
		return errors.Errorf("unexpected parameter %q", elem)
	}
	maxTypes, err := strconv.Atoi(v)
	if err != nil {
		return errors.Wrap(err, "max types")
	}
	c.MaxTypes = maxTypes
	return nil
}

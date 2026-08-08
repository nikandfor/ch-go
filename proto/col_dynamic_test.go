package proto

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ClickHouse/ch-go/internal/gold"
)

// newTestDynamic returns Dynamic of Int64 and String and its columns.
//
// Sorted by type, Columns are Int64, SharedVariant, String.
func newTestDynamic() (*ColDynamic, *ColInt64, *ColStr) {
	var (
		ints   = new(ColInt64)
		strs   = new(ColStr)
		shared = new(ColSharedVariant)
	)
	c := &ColDynamic{
		ColVariant: ColVariant{Elements: []Column{ints, shared, strs}},
		Pool:       []Column{strs, ints},
	}
	return c, ints, strs
}

func TestColDynamicGolden(t *testing.T) {
	v, ints, strs := newTestDynamic()
	require.Equal(t, ColumnType("Dynamic"), v.Type())

	v.AppendRowDiscriminator(0)
	ints.Append(42)
	v.AppendRowDiscriminator(2)
	strs.Append("foo")
	v.AppendNullRow()

	var buf Buffer
	v.EncodeState(&buf)
	v.EncodeColumn(&buf)
	gold.Bytes(t, buf.Buf, "col_dynamic_of_int64_str")
}

func TestColDynamic(t *testing.T) {
	v, ints, strs := newTestDynamic()

	v.AppendRowDiscriminator(0)
	ints.Append(42)
	v.AppendRowDiscriminator(2)
	strs.Append("foo")
	v.AppendNullRow()
	v.AppendRowDiscriminator(0)
	ints.Append(100)
	const rows = 4

	require.Equal(t, rows, v.Rows())
	require.True(t, v.RowIsNull(2))
	require.Equal(t, 1, v.RowOffset(3))
	require.NoError(t, v.Prepare())

	var buf Buffer
	v.EncodeState(&buf)
	v.EncodeColumn(&buf)

	t.Run("Ok", func(t *testing.T) {
		dec, decInts, decStrs := newTestDynamic()

		r := NewReader(bytes.NewReader(buf.Buf))
		require.NoError(t, dec.DecodeState(r))
		require.NoError(t, dec.DecodeColumn(r, rows))

		require.Equal(t, rows, dec.Rows())
		require.Equal(t, uint8(0), dec.RowDiscriminator(0))
		require.Equal(t, int64(42), decInts.Row(dec.RowOffset(0)))
		require.Equal(t, uint8(2), dec.RowDiscriminator(1))
		require.Equal(t, "foo", decStrs.Row(dec.RowOffset(1)))
		require.True(t, dec.RowIsNull(2))
		require.Equal(t, int64(100), decInts.Row(dec.RowOffset(3)))

		dec.Reset()
		require.Equal(t, 0, dec.Rows())
	})
	t.Run("EOF", func(t *testing.T) {
		dec, _, _ := newTestDynamic()
		require.ErrorIs(t, dec.DecodeState(NewReader(bytes.NewReader(nil))), io.EOF)
	})
}

func TestColDynamic_EncodeState(t *testing.T) {
	v, _, _ := newTestDynamic()

	// SharedVariant sorts between Int64 and String.
	d, ok := v.ElementDiscriminator(ColumnTypeString)
	require.True(t, ok)
	require.Equal(t, uint8(2), d)

	var buf Buffer
	v.EncodeState(&buf)

	// Version, number of types and names, without SharedVariant.
	var expected Buffer
	expected.PutUInt64(DynamicV2)
	expected.PutUVarInt(2)
	expected.PutString("Int64")
	expected.PutString("String")
	expected.PutUInt64(VariantDiscriminatorsBasic)

	require.Equal(t, expected.Buf, buf.Buf)
}

func TestColDynamic_NewColumn(t *testing.T) {
	var state Buffer
	state.PutUInt64(DynamicV2)
	state.PutUVarInt(1)
	state.PutString("Int64")
	state.PutUInt64(VariantDiscriminatorsBasic)

	t.Run("Unknown", func(t *testing.T) {
		dec := &ColDynamic{Pool: []Column{new(ColStr)}}
		require.ErrorContains(t, dec.DecodeState(NewReader(bytes.NewReader(state.Buf))), "Int64")
	})
	t.Run("Ok", func(t *testing.T) {
		dec := &ColDynamic{Pool: []Column{new(ColStr)}}
		dec.NewColumn = func(ct ColumnType) (Column, error) {
			require.Equal(t, ColumnType("Int64"), ct)
			return new(ColInt64), nil
		}
		require.NoError(t, dec.DecodeState(NewReader(bytes.NewReader(state.Buf))))

		// Columns match the type list, String is kept in Pool for the
		// next block.
		require.Len(t, dec.Elements, 2)
		require.Equal(t, ColumnTypeInt64, dec.Elements[0].Type())
		require.Equal(t, SharedVariantType, dec.Elements[1].Type())
		require.Len(t, dec.Pool, 2)
	})
	t.Run("SharedInPool", func(t *testing.T) {
		shared := new(ColSharedVariant)
		dec := &ColDynamic{Pool: []Column{new(ColInt64), shared}}
		require.NoError(t, dec.DecodeState(NewReader(bytes.NewReader(state.Buf))))

		// Column of caller is used instead of the internal one.
		require.Len(t, dec.Elements, 2)
		require.Same(t, shared, dec.Elements[1])
	})
}

func TestColDynamic_SharedPosition(t *testing.T) {
	// SharedVariant sorts before String and after Int64.
	for _, tt := range []struct {
		Name  string
		Types []ColumnType
		Want  []ColumnType
	}{
		{
			Name: "Only",
			Want: []ColumnType{SharedVariantType},
		},
		{
			Name:  "First",
			Types: []ColumnType{ColumnTypeString},
			Want:  []ColumnType{SharedVariantType, ColumnTypeString},
		},
		{
			Name:  "Last",
			Types: []ColumnType{ColumnTypeInt64},
			Want:  []ColumnType{ColumnTypeInt64, SharedVariantType},
		},
		{
			Name:  "Middle",
			Types: []ColumnType{ColumnTypeInt64, ColumnTypeString},
			Want:  []ColumnType{ColumnTypeInt64, SharedVariantType, ColumnTypeString},
		},
	} {
		t.Run(tt.Name, func(t *testing.T) {
			var buf Buffer
			buf.PutUInt64(DynamicV2)
			buf.PutUVarInt(uint64(len(tt.Types)))
			for _, v := range tt.Types {
				buf.PutString(v.String())
			}
			buf.PutUInt64(VariantDiscriminatorsBasic)

			dec, _, _ := newTestDynamic()
			require.NoError(t, dec.DecodeState(NewReader(bytes.NewReader(buf.Buf))))

			got := make([]ColumnType, len(dec.Elements))
			for i, v := range dec.Elements {
				got[i] = v.Type()
			}
			require.Equal(t, tt.Want, got)
		})
	}
}

func TestColDynamic_DecodeState(t *testing.T) {
	t.Run("UnsupportedVersion", func(t *testing.T) {
		var buf Buffer
		buf.PutUInt64(DynamicV3)

		dec, _, _ := newTestDynamic()
		require.ErrorContains(t, dec.DecodeState(NewReader(bytes.NewReader(buf.Buf))), "version")
	})
	t.Run("Flattened", func(t *testing.T) {
		var buf Buffer
		buf.PutUInt64(DynamicFlattened)

		dec, _, _ := newTestDynamic()
		require.Error(t, dec.DecodeState(NewReader(bytes.NewReader(buf.Buf))))
	})
	t.Run("TooManyTypes", func(t *testing.T) {
		var buf Buffer
		buf.PutUInt64(DynamicV2)
		buf.PutUVarInt(MaxDynamicTypes + 1)

		dec, _, _ := newTestDynamic()
		require.ErrorContains(t, dec.DecodeState(NewReader(bytes.NewReader(buf.Buf))), "maximum")
	})
	t.Run("SharedInTypeList", func(t *testing.T) {
		var buf Buffer
		buf.PutUInt64(DynamicV2)
		buf.PutUVarInt(1)
		buf.PutString(SharedVariantType.String())

		dec, _, _ := newTestDynamic()
		require.ErrorContains(t, dec.DecodeState(NewReader(bytes.NewReader(buf.Buf))), "unexpected")
	})
}

func TestColDynamic_PoolOverlaps(t *testing.T) {
	var buf Buffer
	buf.PutUInt64(DynamicV2)
	buf.PutUVarInt(1)
	buf.PutString("Int64")
	buf.PutUInt64(VariantDiscriminatorsBasic)

	for _, tt := range []struct {
		Name string
		Pool func(elements []Column) []Column
		Err  bool
	}{
		{Name: "Own", Pool: func([]Column) []Column { return []Column{new(ColInt64)} }},
		{Name: "Nil", Pool: func([]Column) []Column { return nil }},
		{Name: "Same", Pool: func(e []Column) []Column { return e }, Err: true},
		{Name: "Empty", Pool: func(e []Column) []Column { return e[:0] }, Err: true},
		{Name: "Tail", Pool: func(e []Column) []Column { return e[1:] }, Err: true},
	} {
		t.Run(tt.Name, func(t *testing.T) {
			elements := []Column{new(ColInt64), new(ColSharedVariant)}
			dec := &ColDynamic{
				ColVariant: ColVariant{Elements: elements},
				Pool:       tt.Pool(elements),
				NewColumn: func(ColumnType) (Column, error) {
					return new(ColInt64), nil
				},
			}

			err := dec.DecodeState(NewReader(bytes.NewReader(buf.Buf)))
			if tt.Err {
				require.ErrorContains(t, err, "must not share array")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestColDynamic_Prepare(t *testing.T) {
	t.Run("Ok", func(t *testing.T) {
		v, _, _ := newTestDynamic()
		require.NoError(t, v.Prepare())
	})
	t.Run("NoShared", func(t *testing.T) {
		v := &ColDynamic{ColVariant: ColVariant{Elements: []Column{new(ColInt64)}}}
		require.ErrorContains(t, v.Prepare(), "NewDynamic")
	})
	t.Run("Unsorted", func(t *testing.T) {
		v := &ColDynamic{ColVariant: ColVariant{Elements: []Column{
			new(ColStr), new(ColSharedVariant), new(ColInt64),
		}}}
		require.ErrorContains(t, v.Prepare(), "must be sorted")
	})
}

func TestColDynamic_Infer(t *testing.T) {
	t.Run("Plain", func(t *testing.T) {
		v, _, _ := newTestDynamic()
		require.NoError(t, v.Infer(ColumnTypeDynamic))
		require.Equal(t, 0, v.MaxTypes)
		require.Equal(t, ColumnType("Dynamic"), v.Type())
	})
	t.Run("MaxTypes", func(t *testing.T) {
		v, _, _ := newTestDynamic()
		require.NoError(t, v.Infer("Dynamic(max_types=5)"))
		require.Equal(t, 5, v.MaxTypes)
		require.Equal(t, ColumnType("Dynamic(max_types=5)"), v.Type())
	})
	t.Run("Unexpected", func(t *testing.T) {
		v, _, _ := newTestDynamic()
		require.Error(t, v.Infer("Dynamic(foo=1)"))
	})
}

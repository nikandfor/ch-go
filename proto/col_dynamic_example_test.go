package proto_test

import (
	"bytes"
	"fmt"

	"github.com/ClickHouse/ch-go/proto"
)

func ExampleColDynamic_encode() {
	// Types of Dynamic are not part of the column type, they are transferred
	// with the data.
	//
	// Elements are appended sorted by Type() and unique, as in ColVariant,
	// and ColSharedVariant is always among them, so it shifts discriminators
	// of types sorting after it.
	var col proto.ColDynamic
	ints := proto.NewVariantElement[int64](&col.ColVariant, new(proto.ColInt64))
	col.AppendElement(new(proto.ColSharedVariant))
	strs := proto.NewVariantElement[string](&col.ColVariant, new(proto.ColStr))

	ints.Append(42)
	strs.Append("foo")
	col.AppendNullRow()

	fmt.Println(col.Type())
	fmt.Println("Int64", ints.Discriminator())
	fmt.Println("String", strs.Discriminator())
	fmt.Println("rows", col.Rows())

	// Output:
	// Dynamic
	// Int64 0
	// String 2
	// rows 3
}

func ExampleColDynamic_decode() {
	// Columns are taken from Pool to match types of the block, so Pool must
	// not share backing array with Columns.
	var (
		ints proto.ColInt64
		strs proto.ColStr
		col  = proto.ColDynamic{Pool: []proto.Column{&ints, &strs}}
	)

	seedDynamicDecoder(&col)

	// Block carries only the types it has, so discriminators are known after
	// decoding its state, SharedVariant included.
	intDiscr, _ := col.ElementDiscriminator(proto.ColumnTypeInt64)
	strDiscr, _ := col.ElementDiscriminator(proto.ColumnTypeString)
	sharedDiscr, _ := col.ElementDiscriminator(proto.SharedVariantType)

	for i := 0; i < col.Rows(); i++ {
		switch d, off := col.Row(i); d {
		case proto.VariantNullDiscriminator:
			fmt.Println(i, "NULL")
		case intDiscr:
			fmt.Println(i, "Int64", ints.Row(off))
		case strDiscr:
			fmt.Println(i, "String", strs.Row(off))
		case sharedDiscr:
			// AGENT: describe when, why, why you may not ever gen one
		}
	}

	// Output:
	// 0 Int64 42
	// 1 String foo
	// 2 NULL
}

func seedDynamicDecoder(col *proto.ColDynamic) {
	// Dynamic of 42, "foo" and NULL.
	data := []byte{
		2, 0, 0, 0, 0, 0, 0, 0, // serialization version
		2,                          // number of types
		5, 'I', 'n', 't', '6', '4', // type of variant 0
		6, 'S', 't', 'r', 'i', 'n', 'g', // type of variant 2
		0, 0, 0, 0, 0, 0, 0, 0, // discriminators mode
		0, 2, proto.VariantNullDiscriminator, // discriminators
		42, 0, 0, 0, 0, 0, 0, 0, // Int64 rows
		3, 'f', 'o', 'o', // String rows
	}

	r := proto.NewReader(bytes.NewReader(data))
	if err := col.DecodeState(r); err != nil {
		panic(err)
	}
	if err := col.DecodeColumn(r, 3); err != nil {
		panic(err)
	}
}

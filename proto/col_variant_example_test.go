package proto_test

import (
	"bytes"
	"fmt"

	"github.com/ClickHouse/ch-go/proto"
)

func ExampleColVariant_encode() {
	// Variant(Int64, String).
	//
	// Elements are appended sorted by Type() and unique, as ClickHouse sorts
	// variant types, so their discriminators match the server.
	var col proto.ColVariant
	ints := proto.NewVariantElement[int64](&col, new(proto.ColInt64))
	strs := proto.NewVariantElement[string](&col, new(proto.ColStr))

	ints.Append(42)
	strs.Append("foo")
	col.AppendNullRow()

	fmt.Println(col.Type())
	fmt.Println("Int64", ints.Discriminator())
	fmt.Println("String", strs.Discriminator())
	fmt.Println("rows", col.Rows())

	// Output:
	// Variant(Int64, String)
	// Int64 0
	// String 1
	// rows 3
}

func ExampleColVariant_decode() {
	// Variant(Int64, String).
	//
	// Elements are appended sorted by Type() and unique, as ClickHouse sorts
	// variant types, so their discriminators match the server.
	var col proto.ColVariant
	ints := proto.NewVariantElement[int64](&col, new(proto.ColInt64))
	strs := proto.NewVariantElement[string](&col, new(proto.ColStr))

	seedVariantDecoder(&col)

	for i := 0; i < col.Rows(); i++ {
		// Values are stored sparsely, so row of variant d is in its subcolumn
		// at own offset.
		switch d, off := col.Row(i); d {
		case proto.VariantNullDiscriminator:
			fmt.Println(i, "NULL")
		case ints.Discriminator():
			fmt.Println(i, "Int64", ints.Row(off))
		case strs.Discriminator():
			fmt.Println(i, "String", strs.Row(off))
		}
	}

	// Output:
	// 0 Int64 42
	// 1 String foo
	// 2 NULL
}

func seedVariantDecoder(col *proto.ColVariant) {
	// Variant(Int64, String) of 42, "foo" and NULL.
	data := []byte{
		0, 0, 0, 0, 0, 0, 0, 0, // discriminators mode
		0, 1, proto.VariantNullDiscriminator, // discriminators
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

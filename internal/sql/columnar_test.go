package sql

import (
	"testing"
	"unsafe"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestStringColumnAppendArrowCopiesArrowBackedStrings(t *testing.T) {
	alloc := memory.NewGoAllocator()
	cases := []struct {
		name  string
		build func() arrow.Array
	}{
		{
			name: "string",
			build: func() arrow.Array {
				builder := array.NewStringBuilder(alloc)
				defer builder.Release()
				builder.Append("north side block 123456789")
				return builder.NewArray()
			},
		},
		{
			name: "large string",
			build: func() arrow.Array {
				builder := array.NewLargeStringBuilder(alloc)
				defer builder.Release()
				builder.Append("north side block 123456789")
				return builder.NewArray()
			},
		},
		{
			name: "string view",
			build: func() arrow.Array {
				builder := array.NewStringViewBuilder(alloc)
				defer builder.Release()
				builder.Append("north side block 123456789012345")
				return builder.NewArray()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			arr := tc.build()
			defer arr.Release()

			valueGetter, ok := arr.(interface{ Value(int) string })
			if !ok {
				t.Fatalf("array %T does not expose Value(int) string", arr)
			}

			col := &stringColumn{}
			if err := col.AppendArrow(arr); err != nil {
				t.Fatalf("AppendArrow failed: %v", err)
			}

			got, ok := col.Value(0).(string)
			if !ok {
				t.Fatalf("expected string value, got %#v", col.Value(0))
			}
			if got != valueGetter.Value(0) {
				t.Fatalf("unexpected copied value: got %q want %q", got, valueGetter.Value(0))
			}
			if unsafe.StringData(got) == unsafe.StringData(valueGetter.Value(0)) {
				t.Fatalf("expected copied string storage for %T", arr)
			}
		})
	}
}

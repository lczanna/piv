package execute

import (
	"fmt"
	"testing"

	"piv/internal/sql"
)

func benchmarkMDDataSet(b *testing.B, rowCount int) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"m1", "m2", "m3"},
		MeasureCaptions: []string{"M1", "M2", "M3"},
	}
	rows := make([]sql.Row, rowCount)
	for i := 0; i < rowCount; i++ {
		rows[i] = sql.Row{
			"m1": i,
			"m2": i * 2,
			"m3": fmt.Sprintf("v-%d", i),
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := BuildMDDataSet(plan, nil, nil, nil, rows)
		if err != nil {
			b.Fatalf("BuildMDDataSet failed: %v", err)
		}
		if len(out) == 0 {
			b.Fatalf("empty output")
		}
	}
}

func BenchmarkMDDataSet40K(b *testing.B) {
	benchmarkMDDataSet(b, 40000)
}

func BenchmarkMDDataSet127K(b *testing.B) {
	benchmarkMDDataSet(b, 127000)
}

func benchmarkMDDataSetBinaryDirect(b *testing.B, rowCount int, measureCount int, sparseEvery int) {
	plan := LayoutPlan{
		MeasureAliases:  make([]string, measureCount),
		MeasureCaptions: make([]string, measureCount),
	}
	for measureIdx := 0; measureIdx < measureCount; measureIdx++ {
		alias := fmt.Sprintf("m%d", measureIdx+1)
		plan.MeasureAliases[measureIdx] = alias
		plan.MeasureCaptions[measureIdx] = fmt.Sprintf("Measure %03d", measureIdx+1)
	}
	rows := make([]sql.Row, rowCount)
	for rowIdx := 0; rowIdx < rowCount; rowIdx++ {
		row := make(sql.Row, measureCount)
		for measureIdx, alias := range plan.MeasureAliases {
			if sparseEvery > 0 && (rowIdx+measureIdx)%sparseEvery == 0 {
				continue
			}
			row[alias] = rowIdx*measureCount + measureIdx
		}
		rows[rowIdx] = row
	}

	source := newRowRenderResultSource(rows)
	b.ReportAllocs()
	b.SetBytes(int64(rowCount * measureCount))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := buildMDDataSetBinaryEnvelopeWithSource(plan, nil, nil, nil, source, nil, "SID-123")
		if err != nil {
			b.Fatalf("buildMDDataSetBinaryEnvelopeWithSource failed: %v", err)
		}
		if len(out) == 0 {
			b.Fatalf("empty output")
		}
	}
}

func BenchmarkMDDataSetBinaryDirectRows40K(b *testing.B) {
	benchmarkMDDataSetBinaryDirect(b, 40000, 3, 0)
}

func BenchmarkMDDataSetBinaryDirectWideColumns(b *testing.B) {
	benchmarkMDDataSetBinaryDirect(b, 2000, 40, 0)
}

func BenchmarkMDDataSetBinaryDirectSparseCells(b *testing.B) {
	benchmarkMDDataSetBinaryDirect(b, 20000, 8, 3)
}

func BenchmarkMDDataSetBinaryDirectHighCardinalityCaptions(b *testing.B) {
	benchmarkMDDataSetBinaryDirect(b, 127000, 2, 0)
}

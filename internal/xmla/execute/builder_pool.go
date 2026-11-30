package execute

import (
	"strings"
	"sync"
)

const pooledStringBuilderMaxCap = 4 * 1024 * 1024

var stringBuilderPool = sync.Pool{
	New: func() any {
		return &strings.Builder{}
	},
}

func borrowStringBuilder() *strings.Builder {
	b := stringBuilderPool.Get().(*strings.Builder)
	b.Reset()
	return b
}

func releaseStringBuilder(b *strings.Builder) {
	if b == nil {
		return
	}
	if b.Cap() > pooledStringBuilderMaxCap {
		return
	}
	b.Reset()
	stringBuilderPool.Put(b)
}

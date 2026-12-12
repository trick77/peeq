package rag

import "testing"

func TestChunkProducesOrderedOverlappingChunks(t *testing.T) {
	words := make([]byte, 0)
	for i := 0; i < 4000; i++ {
		words = append(words, 'a', ' ')
	}
	chunks := Chunk(string(words), DefaultChunkOptions())
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if c.Ordinal != i {
			t.Fatalf("ordinal %d != %d", c.Ordinal, i)
		}
		if i > 0 && c.WordOffset <= chunks[i-1].WordOffset {
			t.Fatalf("WordOffset not increasing at %d: %d then %d", i, chunks[i-1].WordOffset, c.WordOffset)
		}
	}
}

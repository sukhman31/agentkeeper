package capability

import (
	"math"
	"strings"
	"unicode"
)

const dims = 256

// Embedder converts a text string into a fixed-size float32 vector.
// The vector must be L2-normalized so that cosine similarity reduces to a
// dot product, which is all the Index needs to rank results.
type Embedder interface {
	Embed(text string) []float32
}

// BagOfWords is the built-in embedder. It requires no external dependencies
// or model files. It tokenizes text into lowercase words, maps each word to a
// bucket via FNV-1a hashing, and L2-normalizes the resulting frequency vector.
//
// Quality is sufficient for keyword-level matching (e.g. "browser" matches
// "web browsing agent"). Swap in an ONNX or API-backed Embedder for
// transformer-quality semantic search.
type BagOfWords struct{}

func (BagOfWords) Embed(text string) []float32 {
	vec := make([]float32, dims)
	for _, word := range tokenize(text) {
		vec[fnv1a(word)%dims]++
	}
	return l2normalize(vec)
}

func tokenize(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// fnv1a is FNV-1a over the bytes of s.
func fnv1a(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func l2normalize(vec []float32) []float32 {
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	if sum == 0 {
		return vec
	}
	norm := float32(math.Sqrt(sum))
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}

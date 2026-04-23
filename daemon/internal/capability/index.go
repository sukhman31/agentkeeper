package capability

import (
	"sort"
	"sync"
)

// Index stores one embedding vector per agent and answers ranked search
// queries using cosine similarity. Because vectors are L2-normalized at
// insertion time, cosine similarity equals the dot product — no division needed
// at query time.
type Index struct {
	emb  Embedder
	mu   sync.RWMutex
	vecs map[string][]float32 // agentID → normalized embedding
}

func NewIndex(emb Embedder) *Index {
	return &Index{emb: emb, vecs: make(map[string][]float32)}
}

// Add embeds text and stores the resulting vector for agentID.
// Calling Add again for the same agentID replaces the previous vector.
func (idx *Index) Add(agentID, text string) {
	vec := idx.emb.Embed(text)
	idx.mu.Lock()
	idx.vecs[agentID] = vec
	idx.mu.Unlock()
}

// Remove deletes the stored embedding for agentID.
func (idx *Index) Remove(agentID string) {
	idx.mu.Lock()
	delete(idx.vecs, agentID)
	idx.mu.Unlock()
}

// ScoredAgent pairs an agent ID with its similarity score.
type ScoredAgent struct {
	AgentID string
	Score   float32
}

// Rank embeds query and computes cosine similarity against each candidate.
// Returns candidates sorted by descending score. Candidates absent from the
// index score 0 and sort to the end.
func (idx *Index) Rank(query string, candidates []string) []ScoredAgent {
	qvec := idx.emb.Embed(query)

	idx.mu.RLock()
	scored := make([]ScoredAgent, len(candidates))
	for i, id := range candidates {
		scored[i] = ScoredAgent{AgentID: id, Score: dot(qvec, idx.vecs[id])}
	}
	idx.mu.RUnlock()

	sort.Slice(scored, func(i, j int) bool {
		return scored[i].Score > scored[j].Score
	})
	return scored
}

// dot computes the dot product of two equal-length vectors.
// Since both are L2-normalized this equals their cosine similarity.
func dot(a, b []float32) float32 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

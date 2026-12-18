package memory

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

const (
	// revisionHashVersion is the canonical memory revision hash format marker for v1.
	revisionHashVersion = "corvo.memory.revision.v1"
	// genesisParentHash is the parent_hash of revision seq 1. The memory_revision
	// table stores parent_hash as a plain string; the genesis value is the empty
	// string and every later revision stores the previous revision's hash.
	genesisParentHash = ""
)

// revisionHashDocument is the canonical JSON document hashed for each memory
// revision.
//
// Canonical hash contract:
//
//	hash = lowercase_hex(SHA-256(canonical_json(revisionHashDocument)))
//
// canonical_json is UTF-8 JSON with no insignificant whitespace, struct fields
// in the fixed order below, HTML escaping disabled, and no trailing newline.
// links_json is the canonical JSON snapshot of effective outgoing links,
// sorted by to_kind, to_ref, relation, evidence; it is "[]" when empty.
// The document fields are:
//
//	version             always "corvo.memory.revision.v1"
//	memory_id           memory ID
//	key                 memory key
//	project_id          project ID
//	seq                 1-based contiguous revision sequence within memory_id
//	parent_hash         previous revision hash, or "" for seq 1
//	content             memory content
//	digest              caller-supplied content digest
//	rationale           revision rationale
//	author_principal_id revision author principal ID
//	author_kind         revision author kind
//	forced              whether this revision overwrote without matching parent
//	links_json          canonical effective outgoing links snapshot
type revisionHashDocument struct {
	Version           string `json:"version"`
	MemoryID          string `json:"memory_id"`
	Key               string `json:"key"`
	ProjectID         string `json:"project_id"`
	Seq               int    `json:"seq"`
	ParentHash        string `json:"parent_hash"`
	Content           string `json:"content"`
	Digest            string `json:"digest"`
	Rationale         string `json:"rationale"`
	AuthorPrincipalID string `json:"author_principal_id"`
	AuthorKind        string `json:"author_kind"`
	Forced            bool   `json:"forced"`
	LinksJSON         string `json:"links_json"`
}

type linkSnapshotEntry struct {
	ToKind   string `json:"to_kind"`
	ToRef    string `json:"to_ref"`
	Relation string `json:"relation"`
	Evidence string `json:"evidence"`
}

func computeRevisionHash(p revisionHashParams) (string, error) {
	linksJSON := p.LinksJSON
	if linksJSON == "" {
		linksJSON = "[]"
	}
	doc := revisionHashDocument{
		Version:           revisionHashVersion,
		MemoryID:          p.MemoryID,
		Key:               p.Key,
		ProjectID:         p.ProjectID,
		Seq:               p.Seq,
		ParentHash:        p.ParentHash,
		Content:           p.Content,
		Digest:            p.Digest,
		Rationale:         p.Rationale,
		AuthorPrincipalID: p.AuthorPrincipalID,
		AuthorKind:        p.AuthorKind,
		Forced:            p.Forced,
		LinksJSON:         linksJSON,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	canonical := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

type revisionHashParams struct {
	MemoryID          string
	Key               string
	ProjectID         string
	Seq               int
	ParentHash        string
	Content           string
	Digest            string
	Rationale         string
	AuthorPrincipalID string
	AuthorKind        string
	Forced            bool
	LinksJSON         string
}

// canonicalLinksJSON encodes links as a deterministic JSON array sorted by
// to_kind, to_ref, relation, evidence. Duplicate entries are preserved at this
// layer (callers pass the effective active edge set).
func canonicalLinksJSON(links []LinkInput) (string, error) {
	entries := make([]linkSnapshotEntry, 0, len(links))
	for _, l := range links {
		entries = append(entries, linkSnapshotEntry{
			ToKind:   l.ToKind,
			ToRef:    l.ToRef,
			Relation: l.Relation,
			Evidence: l.Evidence,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ToKind != entries[j].ToKind {
			return entries[i].ToKind < entries[j].ToKind
		}
		if entries[i].ToRef != entries[j].ToRef {
			return entries[i].ToRef < entries[j].ToRef
		}
		if entries[i].Relation != entries[j].Relation {
			return entries[i].Relation < entries[j].Relation
		}
		return entries[i].Evidence < entries[j].Evidence
	})
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(entries); err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

func snapshotLinks(edges []Edge, anchors map[string]Anchor) (string, error) {
	links := make([]LinkInput, 0, len(edges))
	for _, edge := range edges {
		to, ok := anchors[edge.ToAnchorID]
		if !ok {
			return "", fmt.Errorf("memory: edge %s references missing anchor %s", edge.ID, edge.ToAnchorID)
		}
		links = append(links, LinkInput{
			ToKind:   to.Kind,
			ToRef:    to.Ref,
			Relation: edge.Relation,
			Evidence: edge.Evidence,
		})
	}
	return canonicalLinksJSON(links)
}

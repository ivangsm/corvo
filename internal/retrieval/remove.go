package retrieval

import (
	"context"
	"fmt"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/store"
)

// RemoveMemory deletes all indexed chunks and vectors for memoryID in the
// given organization and project scope. It is idempotent: removing a memory
// that has no indexed rows succeeds. The operation is intended for derived
// index cleanup (for example after a memory is archived); the originating
// memory lifecycle event is already audited, so no additional audit or outbox
// event is written here.
func (s *Service) RemoveMemory(ctx context.Context, actor events.Actor, orgID, projectID, memoryID string) error {
	if err := requireActorOrg(actor, orgID); err != nil {
		return err
	}
	if _, err := requiredToken("project_id", projectID); err != nil {
		return err
	}
	if _, err := requiredToken("memory_id", memoryID); err != nil {
		return err
	}
	return s.withTx(ctx, orgID, func(tx *store.Tx) error {
		if _, err := projectTx(ctx, tx, orgID, projectID); err != nil {
			return err
		}
		vars := map[string]any{
			"org_id":     orgID,
			"project_id": projectID,
			"memory_id":  memoryID,
		}
		if err := tx.Exec(ctx,
			`DELETE memory_chunk_vector WHERE org_id = $org_id AND project_id = $project_id AND memory_id = $memory_id;`,
			vars); err != nil {
			return fmt.Errorf("retrieval: delete memory vectors: %w", err)
		}
		if err := tx.Exec(ctx,
			`DELETE memory_chunk WHERE org_id = $org_id AND project_id = $project_id AND memory_id = $memory_id;`,
			vars); err != nil {
			return fmt.Errorf("retrieval: delete memory chunks: %w", err)
		}
		return nil
	})
}

package metishome

import (
	"context"
	"crypto/rand"
)

type proposalKey struct{}

// BeginProposal allocates provenance at a trusted entry point. An ID correlates
// journal rows; possession of it alone grants no permission to execute a deed.
func BeginProposal(ctx context.Context) (context.Context, string) {
	id := "proposal-" + rand.Text()
	return context.WithValue(ctx, proposalKey{}, id), id
}

func ProposalID(ctx context.Context) string {
	id, _ := ctx.Value(proposalKey{}).(string)
	return id
}

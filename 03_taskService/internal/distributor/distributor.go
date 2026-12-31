package distributor

import (
	"context"

	"github.com/google/uuid"
)

type Distributor interface {
	Distribute(ctx context.Context, jobID uuid.UUID, inputURL, outputURL string, taskType string, language string) error
	Publish(ctx context.Context, route string, body []byte) error
}

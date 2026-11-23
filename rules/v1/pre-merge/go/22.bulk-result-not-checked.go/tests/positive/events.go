package events

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

func Publish(ctx context.Context, c *sqs.Client, url string, entries []types.SendMessageBatchRequestEntry) error {
	_, err := c.SendMessageBatch(ctx, &sqs.SendMessageBatchInput{QueueUrl: &url, Entries: entries}) // expect-finding
	return err
}

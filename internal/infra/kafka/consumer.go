package kafka

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/imrtlDrifter/template/internal/config"

	"github.com/twmb/franz-go/pkg/kgo"
)

const pollBatchSize = 12

type recordHandler interface {
	Handle(ctx context.Context, record *kgo.Record) error
}

type consumerLogger interface {
	WarnContext(ctx context.Context, err error, msg string, extra ...any)
}

type Consumer struct {
	client  *kgo.Client
	handler recordHandler
	log     consumerLogger
	timeout time.Duration
}

type partitionResult struct {
	first     *kgo.Record
	last      *kgo.Record
	unhandled *kgo.Record
}

func NewConsumer(cfg config.Kafka, handler recordHandler, log consumerLogger) (*Consumer, error) {
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.DialTimeout(cfg.Timeout),
		kgo.ConsumerGroup(cfg.ConsumerGroup), kgo.ConsumeTopics(cfg.CommandsTopic),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		return nil, fmt.Errorf("create Kafka consumer: %w", err)
	}
	return &Consumer{client: client, handler: handler, log: log, timeout: cfg.Timeout}, nil
}

func (c *Consumer) Run(pollCtx, workCtx context.Context) {
	for pollCtx.Err() == nil {
		fetches := c.client.PollRecords(pollCtx, pollBatchSize)
		fetches.EachError(func(topic string, partition int32, err error) {
			if pollCtx.Err() == nil {
				c.log.WarnContext(pollCtx, err, "command_fetch_failed", "topic", topic, "partition", partition)
			}
		})
		failed := c.handleBatch(pollCtx, workCtx, fetches.Records())
		c.client.AllowRebalance()
		if failed && !waitForBroker(pollCtx) {
			return
		}
	}
}

func (c *Consumer) handleBatch(pollCtx, workCtx context.Context, records []*kgo.Record) bool {
	if len(records) == 0 || pollCtx.Err() != nil {
		return false
	}
	partitions := make(map[int32][]*kgo.Record)
	for _, record := range records {
		partitions[record.Partition] = append(partitions[record.Partition], record)
	}

	var workers sync.WaitGroup
	results := make(chan partitionResult, len(partitions))
	for _, partition := range partitions {
		workers.Go(func() {
			results <- c.handlePartition(pollCtx, workCtx, partition)
		})
	}
	workers.Wait()
	close(results)
	return c.commit(workCtx, results)
}

func (c *Consumer) handlePartition(pollCtx, workCtx context.Context, records []*kgo.Record) partitionResult {
	result := partitionResult{first: records[0]}
	for _, record := range records {
		if pollCtx.Err() != nil || c.handler.Handle(workCtx, record) != nil {
			result.unhandled = record
			break
		}
		result.last = record
	}
	return result
}

func (c *Consumer) commit(ctx context.Context, results <-chan partitionResult) bool {
	var batches []partitionResult
	var handled []*kgo.Record
	for result := range results {
		batches = append(batches, result)
		if result.last != nil {
			handled = append(handled, result.last)
		}
	}

	err := c.commitRecords(ctx, handled)
	if err != nil {
		c.log.WarnContext(ctx, err, "command_commit_failed")
	}

	rewind := make(map[string]map[int32]kgo.EpochOffset)
	for _, result := range batches {
		record := result.unhandled
		if err != nil && result.last != nil {
			record = result.first
		}
		if record != nil {
			offsets := rewind[record.Topic]
			if offsets == nil {
				offsets = make(map[int32]kgo.EpochOffset)
				rewind[record.Topic] = offsets
			}
			offsets[record.Partition] = kgo.EpochOffset{Epoch: record.LeaderEpoch, Offset: record.Offset}
		}
	}
	c.client.SetOffsets(rewind)
	return len(rewind) > 0
}

func (c *Consumer) commitRecords(ctx context.Context, records []*kgo.Record) error {
	if len(records) == 0 {
		return nil
	}
	commitCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.client.CommitRecords(commitCtx, records...)
}

func (c *Consumer) Close(ctx context.Context) error {
	c.client.AllowRebalance()
	leaveCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	err := c.client.LeaveGroupContext(leaveCtx)
	c.client.Close()
	return err
}

func waitForBroker(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

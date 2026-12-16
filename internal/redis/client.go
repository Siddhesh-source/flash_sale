package redis

import (
	"context"
	"embed"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed scripts/*.lua
var scripts embed.FS

type Client struct {
	rdb                                                                      *redis.Client
	reserveScript, confirmScript, releaseScript, compensateScript            *redis.Script
	waitlistJoinScript, waitlistPromoteScript, expireScript, reconcileScript *redis.Script
}

func NewClient(redisURL string) (*Client, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("parse redis URL: %w", err)
	}
	rdb := redis.NewClient(opts)
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		return nil, fmt.Errorf("connect redis: %w", err)
	}
	load := func(name string) (*redis.Script, error) {
		body, err := scripts.ReadFile("scripts/" + name)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		return redis.NewScript(string(body)), nil
	}
	client := &Client{rdb: rdb}
	if client.reserveScript, err = load("reserve.lua"); err != nil {
		return nil, err
	}
	if client.confirmScript, err = load("confirm.lua"); err != nil {
		return nil, err
	}
	if client.releaseScript, err = load("release.lua"); err != nil {
		return nil, err
	}
	if client.compensateScript, err = load("compensate.lua"); err != nil {
		return nil, err
	}
	if client.waitlistJoinScript, err = load("waitlist_join.lua"); err != nil {
		return nil, err
	}
	if client.waitlistPromoteScript, err = load("waitlist_promote.lua"); err != nil {
		return nil, err
	}
	if client.expireScript, err = load("expire.lua"); err != nil {
		return nil, err
	}
	if client.reconcileScript, err = load("reconcile.lua"); err != nil {
		return nil, err
	}
	return client, nil
}

func saleKey(saleID, suffix string) string { return fmt.Sprintf("{sale:%s}:%s", saleID, suffix) }

// Reserve returns 1 for a new hold, 2 for an idempotent replay, -1 for sold out,
// and -2 when the user already has an active reservation.
func (c *Client) Reserve(ctx context.Context, saleID, reservationID, userID, idempotencyKey string, ttl time.Duration) (int64, string, error) {
	result, err := c.reserveScript.Run(ctx, c.rdb, []string{
		saleKey(saleID, "available"), saleKey(saleID, "reserved"), saleKey(saleID, "res:"+reservationID),
		saleKey(saleID, "idem:"+userID+":"+idempotencyKey), saleKey(saleID, "user:"+userID), saleKey(saleID, "expiry"),
	}, userID, reservationID, idempotencyKey, int64(ttl/time.Second), time.Now().Add(ttl).Unix()).Result()
	if err != nil {
		return 0, "", fmt.Errorf("reserve script: %w", err)
	}
	values, ok := result.([]interface{})
	if !ok || len(values) == 0 {
		return 0, "", fmt.Errorf("reserve script returned %T", result)
	}
	code, ok := values[0].(int64)
	if !ok {
		return 0, "", fmt.Errorf("reserve script returned invalid code")
	}
	if len(values) > 1 {
		if id, ok := values[1].(string); ok {
			return code, id, nil
		}
	}
	return code, reservationID, nil
}

func (c *Client) Confirm(ctx context.Context, saleID, reservationID, userID string) (int64, error) {
	result, err := c.confirmScript.Run(ctx, c.rdb, []string{saleKey(saleID, "reserved"), saleKey(saleID, "res:"+reservationID), saleKey(saleID, "user:"+userID)}, reservationID, userID).Int64()
	if err != nil {
		return 0, fmt.Errorf("confirm script: %w", err)
	}
	return result, nil
}

func (c *Client) Release(ctx context.Context, saleID, reservationID, userID string) (int64, error) {
	return c.transition(ctx, c.releaseScript, saleID, reservationID, userID, "release")
}
func (c *Client) Compensate(ctx context.Context, saleID, reservationID, userID string) (int64, error) {
	return c.transition(ctx, c.compensateScript, saleID, reservationID, userID, "compensate")
}

func (c *Client) Expire(ctx context.Context, saleID string, now time.Time, limit int) ([]string, error) {
	values, err := c.expireScript.Run(ctx, c.rdb, []string{
		saleKey(saleID, "available"), saleKey(saleID, "reserved"), saleKey(saleID, "expiry"),
	}, now.Unix(), limit).Result()
	if err != nil {
		return nil, fmt.Errorf("expire script: %w", err)
	}
	items, ok := values.([]interface{})
	if !ok {
		return nil, fmt.Errorf("expire script returned %T", values)
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		id, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("expire script returned invalid reservation")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (c *Client) Reconcile(ctx context.Context, saleID string, observedAvailable, observedReserved, expectedAvailable, expectedReserved int) (bool, error) {
	changed, err := c.reconcileScript.Run(ctx, c.rdb, []string{
		saleKey(saleID, "available"), saleKey(saleID, "reserved"),
	}, observedAvailable, observedReserved, expectedAvailable, expectedReserved).Int64()
	if err != nil {
		return false, fmt.Errorf("reconcile script: %w", err)
	}
	return changed == 1, nil
}

func (c *Client) transition(ctx context.Context, script *redis.Script, saleID, reservationID, userID, name string) (int64, error) {
	result, err := script.Run(ctx, c.rdb, []string{saleKey(saleID, "available"), saleKey(saleID, "reserved"), saleKey(saleID, "res:"+reservationID), saleKey(saleID, "user:"+userID)}, reservationID, userID).Int64()
	if err != nil {
		return 0, fmt.Errorf("%s script: %w", name, err)
	}
	return result, nil
}

func (c *Client) WaitlistJoin(ctx context.Context, saleID, userID string, timestamp int64) (int64, error) {
	return c.waitlistJoinScript.Run(ctx, c.rdb, []string{saleKey(saleID, "available"), saleKey(saleID, "waitlist")}, userID, timestamp).Int64()
}

func (c *Client) WaitlistPromote(ctx context.Context, saleID string) (string, error) {
	return c.waitlistPromoteScript.Run(ctx, c.rdb, []string{saleKey(saleID, "waitlist"), saleKey(saleID, "available"), saleKey(saleID, "reserved")}).Text()
}

func (c *Client) GetClient() *redis.Client { return c.rdb }
func (c *Client) Close() error             { return c.rdb.Close() }

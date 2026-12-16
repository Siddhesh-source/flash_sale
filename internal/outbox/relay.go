package outbox

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/events"
	"github.com/Siddhesh-source/flash-sale/internal/payment"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Relay struct {
	db      *pgxpool.Pool
	pub     *events.Publisher
	payment *payment.Simulator
}

type row struct {
	id        int64
	saleID    uuid.UUID
	eventType string
	payload   []byte
}

func New(db *pgxpool.Pool, pub *events.Publisher, simulator *payment.Simulator) *Relay {
	return &Relay{db: db, pub: pub, payment: simulator}
}

func (r *Relay) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := r.Publish(ctx); err != nil && ctx.Err() == nil {
			log.Printf("outbox relay: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Relay) Publish(ctx context.Context) error {
	rows, err := r.db.Query(ctx, `SELECT id, sale_id, event_type, payload FROM outbox WHERE published_at IS NULL ORDER BY id LIMIT 100`)
	if err != nil {
		return err
	}
	var batch []row
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.saleID, &item.eventType, &item.payload); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, item := range batch {
		if err := r.publishOne(ctx, item); err != nil {
			return err
		}
		if _, err := r.db.Exec(ctx, `UPDATE outbox SET published_at = now() WHERE id = $1 AND published_at IS NULL`, item.id); err != nil {
			return err
		}
	}
	return nil
}

func (r *Relay) publishOne(ctx context.Context, item row) error {
	var payload map[string]interface{}
	if err := json.Unmarshal(item.payload, &payload); err != nil {
		return err
	}
	if item.eventType == "reservation_confirmed" && r.payment != nil {
		if id, ok := payload["reservation_id"].(string); ok {
			r.payment.HandleConfirmed(item.saleID.String(), id, stringValue(payload["user_id"]))
		}
	}
	return r.pub.Publish(ctx, item.saleID.String(), events.Event{Event: item.eventType, Data: payload})
}

func stringValue(value interface{}) string {
	text, _ := value.(string)
	return text
}

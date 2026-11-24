package cart

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

func AddItem(ctx context.Context, c *redis.ClusterClient, cartID, sku string) error {
	for attempt := 0; attempt < 5; attempt++ {
		err := c.HIncrBy(ctx, "cart:"+cartID, sku, 1).Err()
		if err != nil {
			if strings.HasPrefix(err.Error(), "TRYAGAIN") {
				time.Sleep(time.Duration(50<<attempt) * time.Millisecond)
				continue
			}
			return err
		}
		return nil
	}
	return errors.New("cache busy")
}

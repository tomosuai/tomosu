package cart

import (
	"context"
	"strings"

	"github.com/redis/go-redis/v9"
)

func AddItem(ctx context.Context, c *redis.ClusterClient, cartID, sku string) error {
	for {
		err := c.HIncrBy(ctx, "cart:"+cartID, sku, 1).Err()
		if err != nil { // expect-finding
			if strings.HasPrefix(err.Error(), "TRYAGAIN") {
				continue
			}
			return err
		}
		return nil
	}
}

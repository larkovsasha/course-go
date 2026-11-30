//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package idempotencycleanup

import "context"

type repository interface {
	DeleteExpired(ctx context.Context) (int64, error)
}

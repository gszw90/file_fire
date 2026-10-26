package repo

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

type BaseRepo[T any] struct {
	db *gorm.DB
}

func NewBaseRepo[T any](db *gorm.DB) *BaseRepo[T] {
	return &BaseRepo[T]{db: db}
}

func (repo *BaseRepo[T]) Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return repo.db.WithContext(ctx).Transaction(fn)
}

func (repo *BaseRepo[T]) GetDB(ctx context.Context) *gorm.DB {
	return repo.db.WithContext(ctx).Model(new(T))
}

// wrap 保留底层错误，供调用方判断。
func wrap(tx *gorm.DB) error { return tx.Error }

// affected 保留影响行数及底层错误。
func affected(tx *gorm.DB) (int64, error) {
	return tx.RowsAffected, wrap(tx)
}

// first 无匹配记录时返回 nil。
func first[T any](ctx context.Context, q *gorm.DB) (*T, error) {
	var v T
	err := q.WithContext(ctx).Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// all 无匹配记录时返回空切片。
func all[T any](ctx context.Context, q *gorm.DB) ([]T, error) {
	out := []T{}
	return out, wrap(q.WithContext(ctx).Find(&out))
}

// exists 判断是否有匹配记录。
func exists(ctx context.Context, q *gorm.DB) (bool, error) {
	var n int64
	err := q.WithContext(ctx).Limit(1).Count(&n).Error
	return n > 0, err
}

// column 无匹配记录时返回空切片。
func column(ctx context.Context, q *gorm.DB, name string) ([]string, error) {
	out := []string{}
	return out, wrap(q.WithContext(ctx).Pluck(name, &out))
}

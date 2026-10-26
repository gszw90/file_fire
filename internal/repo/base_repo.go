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

// Wrap 保留底层错误，供调用方判断。
func (repo *BaseRepo[T]) Wrap(tx *gorm.DB) error { return tx.Error }

// Affected 保留影响行数及底层错误。
func (repo *BaseRepo[T]) Affected(tx *gorm.DB) (int64, error) {
	return tx.RowsAffected, repo.Wrap(tx)
}

// First 无匹配记录时返回 nil。
func (repo *BaseRepo[T]) First(ctx context.Context, q *gorm.DB) (*T, error) {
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

// All 无匹配记录时返回空切片。
func (repo *BaseRepo[T]) All(ctx context.Context, q *gorm.DB) ([]T, error) {
	out := []T{}
	return out, repo.Wrap(q.WithContext(ctx).Find(&out))
}

// Exists 判断是否有匹配记录。
func (repo *BaseRepo[T]) Exists(ctx context.Context, q *gorm.DB) (bool, error) {
	var n int64
	err := q.WithContext(ctx).Limit(1).Count(&n).Error
	return n > 0, err
}

// Column 无匹配记录时返回空切片。
func (repo *BaseRepo[T]) Column(ctx context.Context, q *gorm.DB, name string) ([]string, error) {
	out := []string{}
	return out, repo.Wrap(q.WithContext(ctx).Pluck(name, &out))
}

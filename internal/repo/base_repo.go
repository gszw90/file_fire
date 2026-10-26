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

// First 无匹配记录时返回 nil。
func (repo *BaseRepo[T]) First(q *gorm.DB) (*T, error) {
	var v T
	err := q.Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// All 无匹配记录时返回空切片。
func (repo *BaseRepo[T]) All(q *gorm.DB) ([]T, error) {
	out := []T{}
	err := q.Find(&out).Error
	return out, err
}

// Exists 判断是否有匹配记录。
func (repo *BaseRepo[T]) Exists(q *gorm.DB) (bool, error) {
	var n int64
	err := q.Limit(1).Count(&n).Error
	return n > 0, err
}

// Column 无匹配记录时返回空切片。
func (repo *BaseRepo[T]) Column(q *gorm.DB, name string) ([]string, error) {
	out := []string{}
	err := q.Pluck(name, &out).Error
	return out, err
}

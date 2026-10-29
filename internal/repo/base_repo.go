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

func (repo *BaseRepo[T]) Transaction(ctx context.Context, callback func(tx *gorm.DB) error) error {
	return repo.db.WithContext(ctx).Transaction(callback)
}

func (repo *BaseRepo[T]) GetDB(ctx context.Context) *gorm.DB {
	return repo.db.WithContext(ctx).Model(new(T))
}

// First 无匹配记录时返回 nil。
func (repo *BaseRepo[T]) First(query *gorm.DB) (*T, error) {
	var record T
	err := query.Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// All 无匹配记录时返回空切片。
func (repo *BaseRepo[T]) All(query *gorm.DB) ([]T, error) {
	records := []T{}
	err := query.Find(&records).Error
	return records, err
}

// Exists 判断是否有匹配记录。
func (repo *BaseRepo[T]) Exists(query *gorm.DB) (bool, error) {
	var count int64
	err := query.Limit(1).Count(&count).Error
	return count > 0, err
}

// Column 无匹配记录时返回空切片。
func (repo *BaseRepo[T]) Column(query *gorm.DB, columnName string) ([]string, error) {
	values := []string{}
	err := query.Pluck(columnName, &values).Error
	return values, err
}

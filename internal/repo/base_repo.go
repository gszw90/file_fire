package repo

import (
	"context"
	"errors"

	"gorm.io/gorm"

	apperr "file_fire/internal/errors"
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

func (repo *BaseRepo[T]) GetDB() *gorm.DB {
	return repo.db.Model(new(T))
}

// wrap maps a GORM failure to storage_unavailable.
func wrap(tx *gorm.DB) error { return apperr.Storage(tx.Error) }

// affected runs a write and reports how many rows it changed.
func affected(tx *gorm.DB) (int64, error) { return tx.RowsAffected, wrap(tx) }

// first loads one row; it returns nil when there is none.
func first[T any](q *gorm.DB) (*T, error) {
	var v T
	err := q.Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Storage(err)
	}
	return &v, nil
}

// all loads every matching row; the result is never nil.
func all[T any](q *gorm.DB) ([]T, error) {
	out := []T{}
	return out, wrap(q.Find(&out))
}

// exists reports whether q matches any row.
func exists(q *gorm.DB) (bool, error) {
	var n int64
	err := q.Limit(1).Count(&n).Error
	return n > 0, apperr.Storage(err)
}

// column loads one string column of every matching row, never nil.
func column(q *gorm.DB, name string) ([]string, error) {
	out := []string{}
	return out, wrap(q.Pluck(name, &out))
}

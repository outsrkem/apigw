package models

import (
	"apigw/src/pkg/common"
	"context"
	"errors"

	"gorm.io/gorm"
)

type ILcCaDao interface {
	CreateLcCa(ctx context.Context, item *OrmLcCa) error
}

// CreateLcCa creates a new CA record
func (d *LcCaDao) CreateLcCa(ctx context.Context, item *OrmLcCa) error {
	return d.db.WithContext(ctx).Create(item).Error
}

// UpdateLcCa Update channel certificate information
func (d *DB) UpdateLcCa(ctx context.Context, id string, data map[string]any) error {
	data["update_time"] = common.CreateTimestamp()
	return d.db.WithContext(ctx).Model(&OrmLcCa{}).Where("id=?", id).Updates(data).Error
}

// GetLcCaByID query record by unique certificate ID
func (d *DB) GetLcCaByID(ctx context.Context, id string) (*OrmLcCa, error) {
	var data OrmLcCa
	err := d.db.WithContext(ctx).Where("id = ?", id).First(&data).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &data, nil
}

// DeleteLcCa delete record by primary key kid
func (d *DB) DeleteLcCa(ctx context.Context, id string) error {
	return d.db.WithContext(ctx).Delete(&OrmLcCa{}, "id = ?", id).Error
}

// ListLcCa paginated query for CA list, return data list and total count
func (d *DB) ListLcCa(ctx context.Context, limit, offset int) ([]*OrmLcCa, int64, error) {
	var list []*OrmLcCa
	var total int64
	query := d.db.WithContext(ctx).Model(&OrmLcCa{})

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := query.Limit(limit).Offset(offset).Order("kid DESC").Find(&list).Error; err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

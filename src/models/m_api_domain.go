// src/models/m_api_domain.go
package models

import (
	"apigw/src/pkg/common"
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

type IApiDomainDao interface {
	Create(ctx context.Context, item *OrmApiDomain) error
	Delete(ctx context.Context, id string) (int64, error)
	ListByGroupId(ctx context.Context, groupID string) ([]*OrmApiDomain, error)
}

func (ad *ApiDomainDao) Create(ctx context.Context, item *OrmApiDomain) error {
	now := common.CreateTimestamp()
	item.CreateTime = now
	item.UpdateTime = now
	return ad.db.WithContext(ctx).Create(item).Error
}

func (ad *ApiDomainDao) Delete(ctx context.Context, id string) (int64, error) {
	result := ad.db.WithContext(ctx).Delete(&OrmApiDomain{}, "id = ?", id)
	return result.RowsAffected, result.Error
}

func (ad *ApiDomainDao) ListByGroupId(ctx context.Context, groupID string) ([]*OrmApiDomain, error) {
	var list []*OrmApiDomain
	err := ad.db.WithContext(ctx).Where("group_id = ?", groupID).Order("kid DESC").Find(&list).Error
	return list, err
}

// GetApiDomainByID queries domain record by primary key id
func (d *DB) GetApiDomainByID(ctx context.Context, id int64) (*OrmApiDomain, error) {
	var data OrmApiDomain
	err := d.db.WithContext(ctx).Where("id = ?", id).First(&data).Error
	if err != nil {
		return nil, err
	}
	return &data, nil
}

// GetApiDomainByUUID 按 uuid 查域名记录（解绑前取 host 用）
func (d *DB) GetApiDomainByUUID(ctx context.Context, id string) (*OrmApiDomain, error) {
	if id == "" {
		return nil, nil
	}
	var item OrmApiDomain
	err := d.db.WithContext(ctx).Where("id = ?", id).First(&item).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// GetApiDomainByName queries domain by domain name with unique index
func (d *DB) GetApiDomainByName(ctx context.Context, name string) (*OrmApiDomain, error) {
	var data OrmApiDomain
	err := d.db.WithContext(ctx).Where("name = ?", name).First(&data).Error
	if err != nil {
		return nil, err
	}
	return &data, nil
}

// UpdateApiDomain updates existing domain configuration record
func (d *DB) UpdateApiDomain(ctx context.Context, item *OrmApiDomain) error {
	item.UpdateTime = time.Now().UnixMilli()
	return d.db.WithContext(ctx).Save(item).Error
}

// ListApiDomain executes paginated domain query, returns record list and total count
func (d *DB) ListApiDomain(ctx context.Context, limit, offset int) ([]*OrmApiDomain, int64, error) {
	var list []*OrmApiDomain
	var total int64
	query := d.db.WithContext(ctx).Model(&OrmApiDomain{})

	err := query.Count(&total).Error
	if err != nil {
		return nil, 0, err
	}
	err = query.Limit(limit).Offset(offset).Order("kid DESC").Find(&list).Error
	return list, total, err
}

// ListAllEnabledApiDomain queries all domains with enabled status(status = 1)
func (d *DB) ListAllEnabledApiDomain(ctx context.Context) ([]*OrmApiDomain, error) {
	var list []*OrmApiDomain
	err := d.db.WithContext(ctx).Where("status = ?", 1).Find(&list).Error
	return list, err
}

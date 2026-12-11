package models

import (
	"apigw/src/pkg/common"
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

const (
	StatusDisable     int8 = 0 // 禁用
	StatusEnable      int8 = 1 // 启用
	PublishUnReleased int8 = 0 // 未发布
	PublishTesting    int8 = 1 // 测试中
	PublishReleased   int8 = 2 // 已发布
	PublishOffline    int8 = 3 // 已下线
)

type IApiInterfaceDao interface {
	OfflineApiById(ctx context.Context, apiId string) error
	OnlineApiById(ctx context.Context, apiId string) error
	UpdateApiStatusById(ctx context.Context, apiID string, status int8) error
}

// UpdateApiStatusById updates api enable/disable status by api id
func (d *ApiInterfaceDao) UpdateApiStatusById(ctx context.Context, apiID string, status int8) error {
	updateTime := common.CreateTimestamp()
	return d.db.WithContext(ctx).Model(&OrmApiInterface{}).
		Where("id = ?", apiID).Updates(map[string]any{
		"status":      status,
		"update_time": updateTime,
	}).Error
}

// OfflineApiById temporarily offline single api, set publish_status to 3
func (d *ApiInterfaceDao) OfflineApiById(ctx context.Context, apiId string) error {
	now := common.CreateTimestamp()
	return d.db.WithContext(ctx).WithContext(ctx).Model(&OrmApiInterface{}).Where("id = ?", apiId).
		Updates(map[string]any{
			"publish":     PublishOffline,
			"update_time": now,
		}).Error
}

// OnlineApiById restore offline api online, set publish_status to 2
func (d *ApiInterfaceDao) OnlineApiById(ctx context.Context, apiId string) error {
	now := common.CreateTimestamp()
	return d.db.WithContext(ctx).WithContext(ctx).Model(&OrmApiInterface{}).Where("id = ?", apiId).
		Updates(map[string]any{
			"publish":     PublishReleased,
			"update_time": now,
		}).Error
}

// CreateApiInterface insert a new api interface record into database
func (d *DB) CreateApiInterface(ctx context.Context, item *OrmApiInterface) error {
	now := common.CreateTimestamp()
	item.CreateTime = now
	item.UpdateTime = now
	return d.db.WithContext(ctx).Create(item).Error
}

// ListApiInterfaceByGroupID query api list under specified group unique uuid
func (d *DB) ListApiInterfaceByGroupID(ctx context.Context, groupID string) ([]*OrmApiInterface, error) {
	var list []*OrmApiInterface
	err := d.db.WithContext(ctx).Where("group_id = ?", groupID).Find(&list).Error
	return list, err
}

// ListApiInterfaceByLcID query all apis bound to specified load channel uuid
func (d *DB) ListApiInterfaceByLcID(ctx context.Context, lcID string) ([]*OrmApiInterface, error) {
	var list []*OrmApiInterface
	err := d.db.WithContext(ctx).Where("lc_id = ?", lcID).Order("kid DESC").Find(&list).Error
	return list, err
}

// UpdateApiInterface update existing api interface record
func (d *DB) UpdateApiInterface(ctx context.Context, id string, data map[string]any) error {
	data["update_time"] = common.CreateTimestamp()
	return d.db.WithContext(ctx).Model(&OrmApiInterface{}).Where("id=?", id).Updates(data).Error
}

// DeleteApiInterface physically delete api record by primary id
func (d *DB) DeleteApiInterface(ctx context.Context, id string) error {
	return d.db.WithContext(ctx).Delete(&OrmApiInterface{}, "id = ?", id).Error
}

// ListApiInterface paginate query api interface list, return record list and total count
func (d *DB) ListApiInterface(ctx context.Context, limit, offset int) ([]*OrmApiInterface, int64, error) {
	var list []*OrmApiInterface
	var total int64
	query := d.db.WithContext(ctx).WithContext(ctx).Model(&OrmApiInterface{})

	err := query.Count(&total).Error
	if err != nil {
		return nil, 0, err
	}
	err = query.Limit(limit).Offset(offset).Order("kid DESC").Find(&list).Error
	return list, total, err
}

// PageApiInterfaceByGroupID 按分组 ID 分页查询 API 接口
func (d *DB) PageApiInterfaceByGroupID(ctx context.Context, groupID string, limit, offset int) ([]*OrmApiInterface, int64, error) {
	var list []*OrmApiInterface
	var total int64
	query := d.db.WithContext(ctx).Model(&OrmApiInterface{}).Where("group_id = ?", groupID)

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := query.Limit(limit).Offset(offset).Order("kid DESC").Find(&list).Error
	return list, total, err
}

// GetApiById query complete latest single api data by unique api id
func (d *DB) GetApiById(ctx context.Context, apiId string) (*OrmApiInterface, error) {
	var item OrmApiInterface
	err := d.db.WithContext(ctx).Where("id = ?", apiId).First(&item).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// ListAllEnabledApiInterface query all apis which are enabled and officially published
// Filter condition: status=1(enabled), publish_status=2(published)
func (d *DB) ListAllEnabledApiInterface(ctx context.Context) ([]*OrmApiInterface, error) {
	var list []*OrmApiInterface
	err := d.db.WithContext(ctx).Where("status = ? AND publish_status = ?", 1, 2).Find(&list).Error
	return list, err
}

// BatchOfflineApiByIds batch offline apis, set publish_status to 3
func (d *DB) BatchOfflineApiByIds(ctx context.Context, apiIDs []string) error {
	now := time.Now().UnixMilli()
	return d.db.WithContext(ctx).Model(&OrmApiInterface{}).
		Where("id IN (?)", apiIDs).
		Updates(map[string]any{
			"publish_status": 3,
			"update_time":    now,
		}).Error
}

// BatchOnlineApiByIds batch restore apis online, set publish_status to 2
func (d *DB) BatchOnlineApiByIds(ctx context.Context, apiIDs []string) error {
	now := time.Now().UnixMilli()
	return d.db.WithContext(ctx).Model(&OrmApiInterface{}).
		Where("id IN (?)", apiIDs).
		Updates(map[string]any{
			"publish_status": 2,
			"update_time":    now,
		}).Error
}

// BatchDisableApiByIds batch permanently disable apis, set status to 0
func (d *DB) BatchDisableApiByIds(ctx context.Context, apiIDs []string) error {
	now := time.Now().UnixMilli()
	return d.db.WithContext(ctx).Model(&OrmApiInterface{}).
		Where("id IN (?)", apiIDs).
		Updates(map[string]any{
			"status":      0,
			"update_time": now,
		}).Error
}

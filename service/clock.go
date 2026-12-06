package service

import (
	"context"
	"fmt"
	"math"
	"time"
)

// dbClockSkew 估计「DB 服务器时钟 - 本机时钟」(TD-11)。
//
// lease_until / next_fire_at / 重试 not-before 全部以 DB 时钟为唯一基准;
// DB 时钟漂移(VM 暂停/NTP 失步)时所有实例会一致地做出错误判断,但没有
// 观测面。这里用 DB 的 unix 时间戳与本机时钟比较:正值 = DB 快。
//
// 用 UNIX_TIMESTAMP()/strftime('%s') 而不是 NOW():时区无关,且扫描成
// 数值不依赖驱动的 time 解析。往返延迟会引入毫秒级误差,阈值 5s 远大于它。
func (s *Service) dbClockSkew(ctx context.Context) (time.Duration, error) {
	if s.db == nil || s.db.Dialector == nil {
		return 0, fmt.Errorf("db clock skew: database not wired")
	}
	dialector := s.db.Dialector
	var epoch float64
	switch dialector.Name() {
	case "mysql":
		if err := s.db.WithContext(ctx).Raw("SELECT UNIX_TIMESTAMP()").Scan(&epoch).Error; err != nil {
			return 0, err
		}
	case "sqlite":
		var sec int64
		if err := s.db.WithContext(ctx).Raw("SELECT strftime('%s','now')").Scan(&sec).Error; err != nil {
			return 0, err
		}
		epoch = float64(sec)
	default:
		return 0, fmt.Errorf("db clock skew: unsupported dialect %q", dialector.Name())
	}
	sec, frac := math.Modf(epoch)
	dbNow := time.Unix(int64(sec), int64(frac*float64(time.Second)))
	return time.Until(dbNow), nil
}

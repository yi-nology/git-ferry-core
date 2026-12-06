//go:build integration

package service

import (
	"context"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// TestMySQLQueueConnectionFaultRecovers 突发连接中断(代理周期性关闭所有
// MySQL 连接):入队必须返回错误而不是挂死/panic;故障移除后队列恢复。
//
// 失败 key 重试的判据是「恰好一条作业且可被认领」,不是 enqueued==true:
// MySQL 在 COMMIT 应答丢失时客户端收到错误、服务端却可能已提交,重试命中
// 活动槽会返回 enqueued=false —— 这是幂等命中,任务仍在队列里。真正的
// 缺陷形态是状态行 active_job_id 指向不存在的作业(孤儿活动槽),此时
// 重试报 false 而作业数为 0,本测试失败。
//
//	GITFERRY_BENCH_MYSQL_DSN=... go test -tags integration ./service \
//	  -run TestMySQLQueueConnectionFaultRecovers -v
func TestMySQLQueueConnectionFaultRecovers(t *testing.T) {
	dsn := os.Getenv("GITFERRY_BENCH_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GITFERRY_BENCH_MYSQL_DSN 未设置,跳过连接故障测试")
	}
	m := regexp.MustCompile(`tcp\(([^)]+)\)`).FindStringSubmatch(dsn)
	require.Len(t, m, 2)
	target := m[1]
	proxy := startFaultProxy(t, target)
	proxyDSN := strings.Replace(dsn, target, proxy.Addr(), 1)

	db, err := gorm.Open(mysql.Open(proxyDSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(8)
	sqlDB.SetConnMaxLifetime(time.Minute)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.ExecutionJob{}, &model.ExecutionTaskState{}))
	if ierr := db.Exec(
		"CREATE UNIQUE INDEX uk_execution_jobs_active_slot ON execution_jobs (active_key)").Error; ierr != nil &&
		!strings.Contains(strings.ToLower(ierr.Error()), "duplicate") {
		require.NoError(t, ierr)
	}
	require.NoError(t, db.Exec("DELETE FROM execution_jobs").Error)
	require.NoError(t, db.Exec("DELETE FROM execution_task_states").Error)

	d := repository.NewExecutionJobRepository(db)
	ctx := context.Background()

	// 1) 故障期:记录失败 key(用于恢复后重试验证)。故障注入按 100ms 周期
	// 关闭连接,入队很快时可能一轮都没撞上,所以循环到至少 3 次失败。
	proxy.SetFailing(true)
	defer proxy.SetFailing(false)
	var failedKeys []string
	failed := 0
	attempts := 0
	for ; attempts < 200 && failed < 3; attempts++ {
		key := fmt.Sprintf("fault-%d", attempts)
		_, err := d.Enqueue(ctx, key, model.TriggerManual, nil)
		if err != nil {
			failed++
			failedKeys = append(failedKeys, key)
		}
	}
	require.GreaterOrEqual(t, failed, 3, "连接故障未生效,测试无意义")
	t.Logf("during fault: failed=%d/%d", failed, attempts)

	// 2) 移除故障后恢复:失败 key 重试不得报错;每个 key 最终恰好一条
	// 作业且在 pending 队列里(重试 enqueued=false = COMMIT 应答丢失后
	// 的幂等命中)。孤儿活动槽会让作业数为 0 或重试恒 false,在此暴露。
	proxy.SetFailing(false)
	time.Sleep(300 * time.Millisecond) // 让池丢弃坏连接
	deduped := 0
	for _, key := range failedKeys {
		ok, err := d.Enqueue(ctx, key, model.TriggerManual, nil)
		require.NoError(t, err, "恢复后重试 %s 应成功", key)
		if !ok {
			deduped++
		}
		var n int64
		require.NoError(t, db.Model(&model.ExecutionJob{}).
			Where("task_key = ?", key).Count(&n).Error)
		require.EqualValues(t, 1, n, "重试 %s 后必须恰好一条作业(ok=%v)", key, ok)
		var job model.ExecutionJob
		require.NoError(t, db.Where("task_key = ?", key).First(&job).Error)
		require.Equal(t, model.JobStatusPending, job.Status, "重试 %s 后作业应可认领", key)
	}

	// 3) 队列可用:新作业可入队并被认领
	const after = 20
	for i := 0; i < after; i++ {
		ok, err := d.Enqueue(ctx, fmt.Sprintf("recover-%d", i), model.TriggerManual, nil)
		require.NoError(t, err)
		require.True(t, ok)
	}
	ids, err := d.ListPendingIDs(ctx, 200)
	require.NoError(t, err)
	require.NotEmpty(t, ids)
	claimed, err := d.Claim(ctx, ids[0], "fault-worker", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	t.Logf("recovered: failed_keys=%d dedup_hit=%d retried_ok; pending=%d", len(failedKeys), deduped, len(ids))
}

// faultProxy 在 failing 置位时周期性关闭所有已建立的连接(模拟突发断连)。
type faultProxy struct {
	ln      net.Listener
	target  string
	failing atomic.Bool
	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	wg      sync.WaitGroup
	stopCh  chan struct{}
}

func startFaultProxy(t *testing.T, target string) *faultProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &faultProxy{
		ln: ln, target: target,
		conns:  map[net.Conn]struct{}{},
		stopCh: make(chan struct{}),
	}
	p.wg.Add(2)
	go p.acceptLoop()
	go p.faultLoop()
	t.Cleanup(func() {
		p.SetFailing(false)
		close(p.stopCh)
		_ = ln.Close()
		p.mu.Lock()
		for c := range p.conns {
			_ = c.Close()
		}
		p.mu.Unlock()
		p.wg.Wait()
	})
	return p
}

func (p *faultProxy) Addr() string { return p.ln.Addr().String() }

func (p *faultProxy) SetFailing(v bool) {
	p.failing.Store(v)
	if v {
		p.closeAll()
	}
}

func (p *faultProxy) closeAll() {
	p.mu.Lock()
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
}

func (p *faultProxy) faultLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			if p.failing.Load() {
				p.closeAll()
			}
		}
	}
}

func (p *faultProxy) acceptLoop() {
	defer p.wg.Done()
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			p.handle(c)
		}()
	}
}

func (p *faultProxy) handle(c net.Conn) {
	defer c.Close()
	up, err := net.Dial("tcp", p.target)
	if err != nil {
		return
	}
	defer up.Close()
	p.mu.Lock()
	p.conns[c] = struct{}{}
	p.conns[up] = struct{}{}
	p.mu.Unlock()
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.conns, c)
			delete(p.conns, up)
			p.mu.Unlock()
			_ = c.Close()
			_ = up.Close()
		})
	}
	pipe := func(dst, src net.Conn) {
		defer closeBoth()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}
	go pipe(up, c)
	pipe(c, up)
}

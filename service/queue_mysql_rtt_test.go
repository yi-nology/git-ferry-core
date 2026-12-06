//go:build integration

package service

import (
	"context"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// TestMySQLQueueRTTBaseline 在 MySQL 前挂一个测试内 TCP 延迟代理,模拟
// 高 RTT 网络下的入队/认领成本(真实内核 TCP,不依赖 toxiproxy/tc)。
//
//	GITFERRY_BENCH_MYSQL_DSN=... GITFERRY_BENCH_RTT_MS=10 \
//	  go test -tags integration ./service -run TestMySQLQueueRTTBaseline -v
//
// 注入方式:每个方向的每次 Read 延迟 RTT/2 ⇒ 一个往返约 RTT。MySQL 一次
// 语句通常包含多个往返(握手/准备/执行/结果),所以加的是**每往返**成本。
func TestMySQLQueueRTTBaseline(t *testing.T) {
	dsn := os.Getenv("GITFERRY_BENCH_MYSQL_DSN")
	rawRTT := os.Getenv("GITFERRY_BENCH_RTT_MS")
	if dsn == "" || rawRTT == "" {
		t.Skip("GITFERRY_BENCH_MYSQL_DSN / GITFERRY_BENCH_RTT_MS 未设置,跳过 RTT 基线")
	}
	rttMS, err := strconv.Atoi(rawRTT)
	require.NoError(t, err)
	require.Positive(t, rttMS)

	m := regexp.MustCompile(`tcp\(([^)]+)\)`).FindStringSubmatch(dsn)
	require.Len(t, m, 2, "DSN 必须含 tcp(host:port)")
	target := m[1]
	proxy := startLatencyProxy(t, target, time.Duration(rttMS/2)*time.Millisecond)
	proxyDSN := strings.Replace(dsn, target, proxy.Addr(), 1)

	db, err := gorm.Open(mysql.Open(proxyDSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(8)
	// 先关连接池、再关代理:否则代理的阻塞读会让清理等待卡住。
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
	const n = 300

	start := time.Now()
	for i := 0; i < n; i++ {
		ok, err := d.Enqueue(ctx, fmt.Sprintf("rtt-%d", i), model.TriggerManual, nil)
		require.NoError(t, err)
		require.True(t, ok)
	}
	enq := time.Since(start)

	ids, err := d.ListPendingIDs(ctx, n)
	require.NoError(t, err)
	require.Len(t, ids, n)
	lat := make([]time.Duration, 0, n)
	start = time.Now()
	for _, id := range ids {
		t0 := time.Now()
		ok, err := d.Claim(ctx, id, "rtt-worker", 5*time.Minute)
		require.NoError(t, err)
		require.True(t, ok)
		lat = append(lat, time.Since(t0))
	}
	claim := time.Since(start)
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	p := func(q float64) time.Duration { return lat[int(float64(len(lat)-1)*q)] }
	t.Logf("rtt=%dms n=%d enqueue=%s(%.0f/s) claim=%s(%.0f/s) p50=%s p99=%s",
		rttMS, n, enq, float64(n)/enq.Seconds(),
		claim, float64(n)/claim.Seconds(), p(0.50), p(0.99))
}

// latencyProxy 单向延迟 TCP 代理:每个方向每次 Read 睡 delay 再转发。
type latencyProxy struct {
	ln     net.Listener
	target string
	delay  time.Duration
	wg     sync.WaitGroup
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
}

func startLatencyProxy(t *testing.T, target string, delay time.Duration) *latencyProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &latencyProxy{ln: ln, target: target, delay: delay, conns: map[net.Conn]struct{}{}}
	p.wg.Add(1)
	go p.acceptLoop()
	t.Cleanup(func() {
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

func (p *latencyProxy) track(c net.Conn, add bool) {
	p.mu.Lock()
	if add {
		p.conns[c] = struct{}{}
	} else {
		delete(p.conns, c)
	}
	p.mu.Unlock()
}

func (p *latencyProxy) Addr() string { return p.ln.Addr().String() }

func (p *latencyProxy) acceptLoop() {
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

func (p *latencyProxy) handle(c net.Conn) {
	defer c.Close()
	up, err := net.Dial("tcp", p.target)
	if err != nil {
		return
	}
	defer up.Close()
	p.track(c, true)
	p.track(up, true)
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			p.track(c, false)
			p.track(up, false)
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
				time.Sleep(p.delay)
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

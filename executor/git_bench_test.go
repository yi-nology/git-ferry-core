//go:build integration

package executor

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/require"
	gitbackend "github.com/yi-nology/go-git-platform/gitbackend"
)

// TestGitRepoSMBaseline 本地 bare 仓库的 push/clone 基线(100MB/1GB 默认,
// 10GB 可选)。CI 不跑;显式设置 GITFERRY_BENCH_GIT=1 开启。
//
// 例:
//
//	GITFERRY_BENCH_GIT=1 go test -tags integration ./executor -run TestGitRepoSMBaseline -v -timeout 30m
//	GITFERRY_BENCH_GIT=1 GITFERRY_BENCH_GIT_SIZES=100,1024,10240 go test -tags integration ./executor -run TestGitRepoSMBaseline -v -timeout 60m
//
// 数据为随机字节(不可压缩),模拟真实二进制/LFS 前场景;本地 file 传输,
// 不含网络 RTT/限速。
func TestGitRepoSMBaseline(t *testing.T) {
	if os.Getenv("GITFERRY_BENCH_GIT") == "" {
		t.Skip("GITFERRY_BENCH_GIT 未设置,跳过 Git 仓库规模基线")
	}
	sizesMB := []int{100, 1024}
	if raw := os.Getenv("GITFERRY_BENCH_GIT_SIZES"); raw != "" {
		sizesMB = sizesMB[:0]
		for _, part := range strings.Split(raw, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(part))
			require.NoError(t, err)
			require.Positive(t, n)
			sizesMB = append(sizesMB, n)
		}
	}
	backend := gitbackend.NewGoGitBackend(gitbackend.Options{})

	for _, mb := range sizesMB {
		mb := mb
		t.Run(fmt.Sprintf("%dMB", mb), func(t *testing.T) {
			root := t.TempDir()
			srcDir := filepath.Join(root, "src")
			dstBare := filepath.Join(root, "dst.git")
			cloneDir := filepath.Join(root, "clone")

			_, err := git.PlainInit(dstBare, true)
			require.NoError(t, err)
			src, err := git.PlainInit(srcDir, false)
			require.NoError(t, err)

			writeRandomFile(t, filepath.Join(srcDir, "big.bin"), int64(mb)<<20)
			wt, err := src.Worktree()
			require.NoError(t, err)
			_, err = wt.Add("big.bin")
			require.NoError(t, err)
			_, err = wt.Commit("big", &git.CommitOptions{
				Author: &object.Signature{Name: "bench", Email: "bench@example.com", When: time.Now()},
			})
			require.NoError(t, err)
			head, err := src.Head()
			require.NoError(t, err)
			_, err = src.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{dstBare}})
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
			defer cancel()

			ref := head.Name().String()
			t0 := time.Now()
			_, err = backend.Push(ctx, gitbackend.PushOptions{
				RepoPath: srcDir,
				Remote:   "origin",
				RefSpecs: []string{ref + ":" + ref},
			})
			require.NoError(t, err)
			pushDur := time.Since(t0)

			t1 := time.Now()
			err = backend.Clone(ctx, gitbackend.CloneOptions{URL: dstBare, Path: cloneDir})
			require.NoError(t, err)
			cloneDur := time.Since(t1)

			t.Logf("repo=%dMB push=%s (%.1f MB/s) clone=%s (%.1f MB/s)",
				mb, pushDur, float64(mb)/pushDur.Seconds(),
				cloneDur, float64(mb)/cloneDur.Seconds())
		})
	}
}

// writeRandomFile 流式写入不可压缩随机字节(1MiB 一块),避免一次性占用
// 内存;10GB 档也能跑。
func writeRandomFile(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	buf := make([]byte, 1<<20)
	for written := int64(0); written < size; {
		n := int64(len(buf))
		if remain := size - written; remain < n {
			n = remain
		}
		_, err := rand.Read(buf[:n])
		require.NoError(t, err)
		_, err = f.Write(buf[:n])
		require.NoError(t, err)
		written += n
	}
}

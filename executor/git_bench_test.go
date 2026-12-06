//go:build integration

package executor

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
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

// TestGitRepoSMBaseline 本地 bare 仓库的 push/fetch 基线(100MB/1GB 默认,
// 10GB 可选)。CI 不跑;显式设置 GITFERRY_BENCH_GIT=1 开启。
//
// 例:
//
//	GITFERRY_BENCH_GIT=1 go test -tags integration ./executor -run TestGitRepoSMBaseline -v -timeout 30m
//	GITFERRY_BENCH_GIT=1 GITFERRY_BENCH_GIT_SIZES=100,1024,10240 go test -tags integration ./executor -run TestGitRepoSMBaseline -v -timeout 60m
//
// 数据为随机字节(不可压缩),模拟真实二进制/LFS 前场景;本地 file 传输,
// 不含网络 RTT/限速。
//
// 磁盘口径:小档位用工作树 commit(工作文件 commit 后删除);≥4GB 档位用
// git fast-import 直接写 **bare 源仓库**(无工作树),push 后删源、bare fetch
// 回来 —— 10GB 档峰值约 20GB,不会把工作机磁盘打满。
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
			dstBare := filepath.Join(root, "dst.git")
			cloneDir := filepath.Join(root, "clone")

			_, err := git.PlainInit(dstBare, true)
			require.NoError(t, err)

			var srcDir, ref string
			if mb >= 4096 {
				srcDir = createBareRepoWithBlob(t, root, int64(mb)<<20)
				ref = "refs/heads/main"
			} else {
				srcDir = filepath.Join(root, "src")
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
				// commit 后对象已落库,push/clone 不依赖工作树:删大文件降低峰值。
				require.NoError(t, os.Remove(filepath.Join(srcDir, "big.bin")))
				head, err := src.Head()
				require.NoError(t, err)
				ref = head.Name().String()
			}
			srcRepo, err := git.PlainOpen(srcDir)
			require.NoError(t, err)
			_, err = srcRepo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{dstBare}})
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()

			t0 := time.Now()
			_, err = backend.Push(ctx, gitbackend.PushOptions{
				RepoPath: srcDir,
				Remote:   "origin",
				RefSpecs: []string{ref + ":" + ref},
			})
			require.NoError(t, err)
			pushDur := time.Since(t0)

			// push 后源仓库不再需要:删掉释放空间(大档位峰值磁盘)。
			require.NoError(t, os.RemoveAll(srcDir))

			// ≥4GB 档不做工作树 clone(工作树+对象需要再 ~20GB):改为
			// bare fetch(只拉对象),对应生产 source_fetch 指标。
			if mb >= 4096 {
				bare, err := git.PlainInit(cloneDir, true)
				require.NoError(t, err)
				_, err = bare.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{dstBare}})
				require.NoError(t, err)
				t1 := time.Now()
				err = bare.Fetch(&git.FetchOptions{
					RemoteName: "origin",
					RefSpecs:   []config.RefSpec{"+refs/heads/*:refs/heads/*"},
					Force:      true,
				})
				require.NoError(t, err)
				fetchDur := time.Since(t1)
				t.Logf("repo=%dMB push=%s (%.1f MB/s) bare-fetch=%s (%.1f MB/s)",
					mb, pushDur, float64(mb)/pushDur.Seconds(),
					fetchDur, float64(mb)/fetchDur.Seconds())
				return
			}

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

// writeRandomFile 流式写入不可压缩随机字节(1MiB 一块)。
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

// createBareRepoWithBlob 用 git fast-import 把指定大小的随机 blob 直接写入
// bare 仓库(无工作树),返回仓库路径。用于 10GB 档位控制峰值磁盘。
func createBareRepoWithBlob(t *testing.T, root string, size int64) string {
	t.Helper()
	src := filepath.Join(root, "src.git")
	require.NoError(t, exec.Command("git", "init", "--bare", "-q", src).Run())

	cmd := exec.Command("git", "fast-import", "--quiet") //nolint:gosec // 测试内固定 git 子命令
	cmd.Dir = src
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())

	w := bufio.NewWriterSize(stdin, 1<<20)
	_, err = fmt.Fprintf(w,
		"commit refs/heads/main\ncommitter bench <bench@example.com> %d +0000\ndata 3\nbig\n"+
			"M 100644 inline big.bin\ndata %d\n",
		time.Now().Unix(), size)
	require.NoError(t, err)
	buf := make([]byte, 1<<20)
	for written := int64(0); written < size; {
		n := int64(len(buf))
		if remain := size - written; remain < n {
			n = remain
		}
		_, err := rand.Read(buf[:n])
		require.NoError(t, err)
		_, err = w.Write(buf[:n])
		require.NoError(t, err)
		written += n
	}
	_, err = w.WriteString("\n")
	require.NoError(t, err)
	require.NoError(t, w.Flush())
	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait(), "git fast-import: %s", stderr.String())
	return src
}

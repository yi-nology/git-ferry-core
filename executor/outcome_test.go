package executor

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
)

// TestAggregateRunStatus 四值聚合的确定性(#56 单源)。
// 反向验证:把 AggregateRunStatus 改回硬编码 failed,unknown/partial 用例变红。
func TestAggregateRunStatus(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil → success", nil, model.StatusSuccess},
		{"普通错误 → failed", errors.New("auth failed: bad token"), model.StatusFailed},
		{"ambiguous 标记 → unknown", &ambiguousError{errors.New("connection reset by peer")}, model.StatusUnknown},
		{"partial 标记 → partial", &partialPushError{error: errors.New("push rejected"), pushed: 2, total: 5}, model.StatusPartial},
		{
			"ambiguous 穿透 oekit Wrap 链(= pushStage 出口形态)",
			oekiterrors.Wrap(&ambiguousError{errors.New("i/o timeout")}, "push failed after 3 attempts"),
			model.StatusUnknown,
		},
		{
			"partial 穿透 Wrap 链(= retry.Do 返回形态)",
			oekiterrors.Wrap(&partialPushError{error: errors.New("rejected"), pushed: 1, total: 3}, "push failed after 3 attempts"),
			model.StatusPartial,
		},
		{
			"嵌套双层 Wrap 仍可解(分类在最内层)",
			oekiterrors.Wrap(oekiterrors.Wrap(&ambiguousError{errors.New("timed out")}, "retry aborted"), "outer"),
			model.StatusUnknown,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, AggregateRunStatus(tc.err))
		})
	}
}

// TestIsAmbiguousPushError 连接层中断 vs 明确拒绝的边界(#56)。
// 只有「请求可能已发出」的形态才是 ambiguous;连不上/被拒是真 failed。
func TestIsAmbiguousPushError(t *testing.T) {
	ambiguous := []error{
		errors.New("read tcp: connection reset by peer"),
		errors.New("write |1: broken pipe"),
		errors.New("unexpected EOF"),
		errors.New("dial tcp: i/o timeout"),
		errors.New("net/http: request canceled (Client.Timeout exceeded)"),
		context.DeadlineExceeded,
		context.Canceled,
		fmt.Errorf("push failed after 3 attempts: %w", errors.New("connection reset by peer")),
	}
	for _, err := range ambiguous {
		assert.True(t, isAmbiguousPushError(err), "应判 ambiguous: %v", err)
	}

	notAmbiguous := []error{
		errors.New("authentication failed: 401"),
		errors.New("repository not found"),
		errors.New("[remote rejected] main -> main (non-fast-forward)"),
		errors.New("connection refused"),
		errors.New("could not read Username for 'https://github.com'"),
		nil,
	}
	for _, err := range notAmbiguous {
		assert.False(t, isAmbiguousPushError(err), "不应判 ambiguous: %v", err)
	}
}

// TestPartialPushErrorCounts 部分推进计数可读(诊断/日志用)。
func TestPartialPushErrorCounts(t *testing.T) {
	err := &partialPushError{error: errors.New("rejected"), pushed: 2, total: 5}
	assert.Equal(t, 2, err.Pushed())
	assert.Equal(t, 5, err.Total())
	assert.Contains(t, err.Error(), "rejected")
}

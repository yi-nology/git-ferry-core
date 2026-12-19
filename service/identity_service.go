package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidUsername    = errors.New("invalid username")
	ErrUserExists         = errors.New("user already exists")
	ErrUserNotFound       = errors.New("user not found")
	ErrLastAdmin          = errors.New("cannot remove the last active admin")
	ErrBootstrapDone      = errors.New("bootstrap skipped: users already exist")
	ErrExternalIdentity   = errors.New("external identity requires a subject")
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9._-]{3,64}$`)

type CreateUserInput struct {
	Username           string
	DisplayName        string
	Email              string
	Password           string
	Role               string
	MustChangePassword bool
}

type UpdateUserInput struct {
	DisplayName *string
	Email       *string
}

// AuthService 身份与会话服务（core 持有数据，壳层负责传输）。
type AuthService struct {
	db       *gorm.DB
	users    *repository.UserRepository
	roles    *repository.RoleBindingRepository
	sessions *repository.AuthSessionRepository
	keys     *repository.APIKeyRepository
	groups   *repository.GroupRepository

	minPasswordLen int
	maxPasswordLen int
	// now 登录限流等判定用的时钟(nil=time.Now);测试注入用。
	now func() time.Time
}

func NewAuthService(db *gorm.DB) *AuthService {
	return &AuthService{
		db:       db,
		users:    repository.NewUserRepository(db),
		roles:    repository.NewRoleBindingRepository(db),
		sessions: repository.NewAuthSessionRepository(db),
		keys:     repository.NewAPIKeyRepository(db),
		groups:   repository.NewGroupRepository(db),

		minPasswordLen: 12,
		maxPasswordLen: 128,
	}
}

// SetPasswordPolicy 由壳层启动时注入（auth.password 配置）。
func (s *AuthService) SetPasswordPolicy(minLen, maxLen int) {
	if minLen > 0 {
		s.minPasswordLen = minLen
	}
	if maxLen > 0 {
		s.maxPasswordLen = maxLen
	}
}

func (s *AuthService) validatePassword(username, password string) error {
	return ValidatePasswordPolicyBounds(username, password, s.minPasswordLen, s.maxPasswordLen)
}

func normalizeUsername(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func mapUserErr(err error) error {
	if errors.Is(err, repository.ErrNotFound) {
		return ErrUserNotFound
	}
	return err
}

// Authenticate 校验本地密码；用户不存在/已停用/密码错统一返回 ErrInvalidCredentials。
func (s *AuthService) Authenticate(ctx context.Context, username, password string) (*model.User, error) {
	u, err := s.users.GetByUsername(ctx, normalizeUsername(username))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			burnPasswordCheck(password)
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	if u.Status != model.UserStatusActive || u.PasswordHash == "" {
		burnPasswordCheck(password)
		return nil, ErrInvalidCredentials
	}
	if !VerifyPassword(u.PasswordHash, password) {
		return nil, ErrInvalidCredentials
	}
	now := time.Now().UTC()
	_ = s.users.TouchLastLogin(ctx, u.ID, now)
	u.LastLoginAt = &now
	return u, nil
}

var (
	dummyHashOnce sync.Once
	dummyHash     string
)

// burnPasswordCheck 用户不存在时也执行一次固定参数 Argon2id，减少时序差异。
func burnPasswordCheck(password string) {
	dummyHashOnce.Do(func() { dummyHash, _ = HashPassword("git-ferry-dummy-password") })
	if dummyHash != "" {
		VerifyPassword(dummyHash, password)
	}
}

func (s *AuthService) CreateUser(ctx context.Context, in CreateUserInput) (*model.User, error) {
	username := normalizeUsername(in.Username)
	if !usernamePattern.MatchString(username) {
		return nil, ErrInvalidUsername
	}
	if err := s.validatePassword(username, in.Password); err != nil {
		return nil, err
	}
	role := in.Role
	if role == "" {
		role = model.RoleReadonly
	}
	if model.RoleRank(role) == 0 {
		return nil, errors.New("invalid role")
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	if _, err := s.users.GetByUsername(ctx, username); err == nil {
		return nil, ErrUserExists
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	u := &model.User{
		Username:           username,
		DisplayName:        strings.TrimSpace(in.DisplayName),
		Email:              strings.TrimSpace(in.Email),
		Source:             model.UserSourceLocal,
		PasswordHash:       hash,
		MustChangePassword: in.MustChangePassword,
		Status:             model.UserStatusActive,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(u).Error; err != nil {
			return err
		}
		return tx.Create(&model.RoleBinding{
			SubjectType: "user", SubjectID: u.ID, Role: role,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (s *AuthService) UpdateUser(ctx context.Context, userID uint, in UpdateUserInput) (*model.User, error) {
	if _, err := s.users.GetByID(ctx, userID); err != nil {
		return nil, mapUserErr(err)
	}
	fields := map[string]any{}
	if in.DisplayName != nil {
		fields["display_name"] = strings.TrimSpace(*in.DisplayName)
	}
	if in.Email != nil {
		fields["email"] = strings.TrimSpace(*in.Email)
	}
	if len(fields) > 0 {
		// 只更新用户资料列：整行 Update 会用加载时的 password_hash/status
		// 覆盖并发发生的改密/停用。
		if err := s.users.UpdateFields(ctx, userID, fields); err != nil {
			return nil, err
		}
	}
	return s.users.GetByID(ctx, userID)
}

// SetUserStatus 启用/停用；停用同时吊销全部会话与 Key。
func (s *AuthService) SetUserStatus(ctx context.Context, userID uint, status string, actor uint) error {
	if status != model.UserStatusActive && status != model.UserStatusDisabled {
		return errors.New("invalid user status")
	}
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return mapUserErr(err)
	}
	if u.Status == status {
		return nil
	}
	if status == model.UserStatusDisabled {
		role, _ := s.EffectiveRole(ctx, userID)
		if role == model.RoleAdmin {
			n, err := s.roles.CountActiveAdmins(ctx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.User{}).Where("id = ?", userID).Update("status", status).Error; err != nil {
			return err
		}
		if status != model.UserStatusDisabled {
			return nil
		}
		if err := tx.Model(&model.AuthSession{}).
			Where("user_id = ? AND revoked_at IS NULL", userID).
			Update("revoked_at", time.Now().UTC()).Error; err != nil {
			return err
		}
		return tx.Model(&model.APIKey{}).
			Where("user_id = ? AND revoked_at IS NULL", userID).
			Update("revoked_at", time.Now().UTC()).Error
	})
}

// SetUserRole 写全局角色绑定；最后一个 active admin 不可降权。
func (s *AuthService) SetUserRole(ctx context.Context, userID uint, role string, actor uint) error {
	if model.RoleRank(role) == 0 {
		return errors.New("invalid role")
	}
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return mapUserErr(err)
	}
	old, _ := s.EffectiveRole(ctx, userID)
	if u.Status == model.UserStatusActive && old == model.RoleAdmin && role != model.RoleAdmin {
		n, err := s.roles.CountActiveAdmins(ctx)
		if err != nil {
			return err
		}
		if n <= 1 {
			return ErrLastAdmin
		}
	}
	return s.roles.Upsert(ctx, &model.RoleBinding{
		SubjectType: "user", SubjectID: userID, Role: role, CreatedBy: actor,
	})
}

func (s *AuthService) EffectiveRole(ctx context.Context, userID uint) (string, error) {
	b, err := s.roles.GetGlobal(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return model.RoleReadonly, nil
		}
		return "", err
	}
	if model.RoleRank(b.Role) == 0 {
		return model.RoleReadonly, nil
	}
	return b.Role, nil
}

// EffectiveRoles 批量形态的 EffectiveRole:一次 IN 查询拿全列表页的角色。
// 语义与单条版一致:无绑定或 rank 0 ⇒ readonly。
func (s *AuthService) EffectiveRoles(ctx context.Context, userIDs []uint) (map[uint]string, error) {
	out := make(map[uint]string, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	bindings, err := s.roles.GetGlobalByUsers(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range userIDs {
		out[id] = model.RoleReadonly
	}
	for _, b := range bindings {
		if model.RoleRank(b.Role) == 0 {
			continue
		}
		out[b.SubjectID] = b.Role
	}
	return out, nil
}

func (s *AuthService) ListUsers(ctx context.Context, f repository.UserFilter) ([]*model.User, int64, error) {
	return s.users.List(ctx, f)
}

func (s *AuthService) GetUser(ctx context.Context, userID uint) (*model.User, error) {
	u, err := s.users.GetByID(ctx, userID)
	return u, mapUserErr(err)
}

func (s *AuthService) UserCount(ctx context.Context) (int64, error) {
	return s.users.Count(ctx)
}

func (s *AuthService) FindBootstrapAdmin(ctx context.Context) (*model.User, error) {
	u, err := s.users.FindBootstrapAdmin(ctx)
	return u, mapUserErr(err)
}

// BootstrapAdmin 空库时创建首个管理员；已有用户返回 ErrBootstrapDone。
func (s *AuthService) BootstrapAdmin(ctx context.Context, username, password string) (*model.User, error) {
	n, err := s.users.Count(ctx)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, ErrBootstrapDone
	}
	u, err := s.CreateUser(ctx, CreateUserInput{
		Username: username, DisplayName: "Administrator", Password: password,
		Role: model.RoleAdmin, MustChangePassword: true,
	})
	if err != nil {
		return nil, err
	}
	if err := s.users.UpdateFields(ctx, u.ID, map[string]any{"source": model.UserSourceBootstrap}); err != nil {
		return nil, err
	}
	u.Source = model.UserSourceBootstrap
	return u, nil
}

func sanitizeUsername(s string) string {
	s = normalizeUsername(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), ".-_")
	if len(out) < 3 {
		return "sso"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

func (s *AuthService) uniqueUsername(ctx context.Context, base, externalID string) (string, error) {
	candidate := base
	for i := 0; i < 100; i++ {
		_, err := s.users.GetByUsername(ctx, candidate)
		if errors.Is(err, repository.ErrNotFound) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		h := sha256.Sum256([]byte(externalID))
		suffix := hex.EncodeToString(h[:])[:6]
		if i == 0 {
			candidate = base + "-" + suffix
		} else {
			candidate = base + "-" + suffix + "-" + strconv.Itoa(i)
		}
		if len(candidate) > 64 {
			candidate = candidate[:64]
		}
	}
	return "", ErrUserExists
}

// EnsureExternalUser OIDC JIT：按 (issuer|sub) 幂等建/查用户。
func (s *AuthService) EnsureExternalUser(ctx context.Context, source, issuer, subject, username, email, initialRole string) (*model.User, error) {
	if subject == "" {
		// issuer 可为空（单 IdP 部署允许不校验 iss，配置注释如此）；
		// 身份键仍是 "issuer|sub"，空 issuer 退化为 "|sub"。
		return nil, ErrExternalIdentity
	}
	extID := issuer + "|" + subject
	if u, err := s.users.GetByExternalID(ctx, extID); err == nil {
		return u, nil
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	uname, err := s.uniqueUsername(ctx, sanitizeUsername(username), extID)
	if err != nil {
		return nil, err
	}
	role := initialRole
	if model.RoleRank(role) == 0 {
		role = model.RoleReadonly
	}
	u := &model.User{
		Username: uname, DisplayName: strings.TrimSpace(username), Email: strings.TrimSpace(email),
		Source: source, ExternalID: &extID, Status: model.UserStatusActive,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(u).Error; err != nil {
			return err
		}
		return tx.Create(&model.RoleBinding{SubjectType: "user", SubjectID: u.ID, Role: role}).Error
	})
	if err != nil {
		// 并发 JIT：外部身份唯一索引命中 → 回读已存在用户。
		if existing, gerr := s.users.GetByExternalID(ctx, extID); gerr == nil {
			return existing, nil
		}
		return nil, err
	}
	return u, nil
}

// FindBootstrapUser 返回首个 bootstrap 用户（含 disabled；环境 Key 映射用）。
func (s *AuthService) FindBootstrapUser(ctx context.Context) (*model.User, error) {
	u, err := s.users.FindBootstrapUser(ctx)
	return u, mapUserErr(err)
}

// EffectiveAccess 聚合用户直接绑定与所属组绑定：全局角色 + 各项目最高角色（E2）。
// 全局角色缺省 readonly（兼容 E1）；项目角色只含 project_id>0 的绑定。
func (s *AuthService) EffectiveAccess(ctx context.Context, userID uint) (string, map[uint]string, error) {
	groupIDs, err := s.groups.GroupIDsForUser(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	bindings, err := s.roles.ListForUserAndGroups(ctx, userID, groupIDs)
	if err != nil {
		return "", nil, err
	}
	global := model.RoleReadonly
	projects := map[uint]string{}
	for _, b := range bindings {
		if model.RoleRank(b.Role) == 0 {
			continue
		}
		if b.ProjectID == 0 {
			if model.RoleRank(b.Role) > model.RoleRank(global) {
				global = b.Role
			}
			continue
		}
		if cur := projects[b.ProjectID]; model.RoleRank(b.Role) > model.RoleRank(cur) {
			projects[b.ProjectID] = b.Role
		}
	}
	return global, projects, nil
}

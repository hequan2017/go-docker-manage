package api

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"github.com/zeromicro/go-zero/core/logx"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// 注册赠送余额（分）：¥50。
const registerBonusCents int64 = 5000

// usernameRe 用户名规则：3-32 位字母、数字或下划线，避免中文/空格带来的登录歧义。
var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

// 请求体。
type registerReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Nickname string `json:"nickname"`
}

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// 响应体。
type loginResp struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	User      userView  `json:"user"`
}

// userView 对外用户视图，绝不包含密码哈希。
type userView struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	Nickname     string    `json:"nickname"`
	Role         string    `json:"role"`
	Status       string    `json:"status"`
	BalanceCents int64     `json:"balanceCents"`
	FrozenCents  int64     `json:"frozenCents"`
	CreatedAt    time.Time `json:"createdAt"`
}

// jwtClaims 控制面 JWT 负载；role 只用于展示，鉴权以数据库里的实时角色为准。
type jwtClaims struct {
	UID      int64  `json:"uid"`
	Username string `json:"username"`
	Role     string `json:"role"`
	jwt.RegisteredClaims
}

// issueJWT 用 HS256 签发访问令牌。
func (s *Server) issueJWT(u *store.User) (string, time.Time, error) {
	now := time.Now()
	exp := now.Add(time.Duration(s.cfg.Auth.ExpireSeconds) * time.Second)
	claims := jwtClaims{
		UID:      u.ID,
		Username: u.Username,
		Role:     u.Role,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.cfg.Name,
			Subject:   strconv.FormatInt(u.ID, 10),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.cfg.Auth.Secret))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("签发 JWT 失败: %w", err)
	}
	return signed, exp, nil
}

// parseJWT 校验签名算法、签名与过期时间。
func (s *Server) parseJWT(raw string) (*jwtClaims, error) {
	claims := &jwtClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("不支持的签名算法: %v", t.Header["alg"])
		}
		return []byte(s.cfg.Auth.Secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if claims.UID <= 0 {
		return nil, errors.New("令牌缺少 uid")
	}
	return claims, nil
}

// loadUserView 读取用户钱包并组装对外视图。
func (s *Server) loadUserView(u *store.User) (userView, error) {
	var wallet store.Wallet
	if err := s.db.First(&wallet, "user_id = ?", u.ID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return userView{}, err
	}
	return userView{
		ID:           u.ID,
		Username:     u.Username,
		Nickname:     u.Nickname,
		Role:         u.Role,
		Status:       u.Status,
		BalanceCents: wallet.BalanceCents,
		FrozenCents:  wallet.FrozenCents,
		CreatedAt:    u.CreatedAt,
	}, nil
}

// handleRegister 注册普通用户，创建钱包并赠送 ¥50 演示余额。
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerReq
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, err)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.Nickname = strings.TrimSpace(req.Nickname)
	if !usernameRe.MatchString(req.Username) {
		writeErr(w, CodeBadRequest, "用户名需为 3-32 位字母、数字或下划线")
		return
	}
	if n := len(req.Password); n < 6 || n > 64 {
		writeErr(w, CodeBadRequest, "密码长度需在 6-64 之间")
		return
	}
	if req.Nickname == "" {
		req.Nickname = req.Username
	}
	if utf8.RuneCountInString(req.Nickname) > 32 {
		writeErr(w, CodeBadRequest, "昵称最长 32 个字符")
		return
	}

	var existing int64
	if err := s.db.Model(&store.User{}).Where("username = ?", req.Username).Count(&existing).Error; err != nil {
		respondError(w, err)
		return
	}
	if existing > 0 {
		writeErr(w, CodeConflict, "用户名已被占用")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		respondError(w, fmt.Errorf("生成密码哈希失败: %w", err))
		return
	}
	var user store.User
	err = s.db.Transaction(func(tx *gorm.DB) error {
		user = store.User{Username: req.Username, PasswordHash: string(hash), Nickname: req.Nickname, Role: store.RoleUser, Status: store.UserActive}
		if err := tx.Create(&user).Error; err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return errConflict("用户名已被占用")
			}
			return err
		}
		if err := tx.Create(&store.Wallet{UserID: user.ID, BalanceCents: registerBonusCents}).Error; err != nil {
			return err
		}
		return tx.Create(&store.WalletTransaction{
			UserID:            user.ID,
			Type:              store.TxBonus,
			AmountCents:       registerBonusCents,
			BalanceAfterCents: registerBonusCents,
			Remark:            "注册赠送",
		}).Error
	})
	if err != nil {
		respondError(w, err)
		return
	}
	// 注册赠送保留但必须留痕：生产环境这是“无支付入账”，应与演示充值一起评估关闭。
	logx.Infof("[演示赠送] 用户 %s 注册赠送 %s，请确认该环境允许无支付入账", user.Username, yuan(registerBonusCents))

	token, exp, err := s.issueJWT(&user)
	if err != nil {
		respondError(w, err)
		return
	}
	view, err := s.loadUserView(&user)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, loginResp{Token: token, ExpiresAt: exp, User: view})
}

// handleLogin 用户名密码登录，成功后返回 JWT 与用户信息。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, err)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeErr(w, CodeBadRequest, "用户名和密码不能为空")
		return
	}

	var user store.User
	if err := s.db.Where("username = ?", req.Username).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeErr(w, CodeUnauthorized, "用户名或密码错误")
			return
		}
		respondError(w, err)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)) != nil {
		writeErr(w, CodeUnauthorized, "用户名或密码错误")
		return
	}
	if user.Status != store.UserActive {
		writeErr(w, CodeForbidden, "账号已被禁用")
		return
	}

	token, exp, err := s.issueJWT(&user)
	if err != nil {
		respondError(w, err)
		return
	}
	view, err := s.loadUserView(&user)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, loginResp{Token: token, ExpiresAt: exp, User: view})
}

// handleMe 返回当前用户与余额。
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	view, err := s.loadUserView(user)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, view)
}

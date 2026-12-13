package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/zeromicro/go-zero/core/logx"
)

// 统一响应格式与业务错误码。
//
// 所有接口返回 {"code":0,"msg":"ok","data":...}；错误时 HTTP 状态取错误码前三位，
// 例如 40901 → 409，50200 → 502，方便客户端只判断 code 也能拿到语义。
const (
	// CodeOK 成功。
	CodeOK = 0
	// CodeBadRequest 参数错误。
	CodeBadRequest = 40000
	// CodeUnauthorized 未登录或令牌失效。
	CodeUnauthorized = 40100
	// CodeForbidden 无权限（非管理员、账号禁用、越权访问他人会话）。
	CodeForbidden = 40300
	// CodeNotFound 资源不存在。
	CodeNotFound = 40400
	// CodeConflict 状态冲突（如重复用户名）。
	CodeConflict = 40900
	// CodeInsufficientBalance 余额不足以完成预授权/扣费。
	CodeInsufficientBalance = 40901
	// CodeNoNodeAvailable 没有满足容量与区域的在线节点。
	CodeNoNodeAvailable = 40902
	// CodeSessionState 会话状态不允许当前操作。
	CodeSessionState = 40903
	// CodeInternal 服务器内部错误。
	CodeInternal = 50000
	// CodeBadGateway 上游（节点/signaling）不可用。
	CodeBadGateway = 50200
)

// response 统一响应体。
type response struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

// apiError 携带业务错误码的错误；在事务闭包里返回后由 respondError 统一转换。
type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

// Code 返回业务错误码，便于调用方按码分支。
func (e *apiError) Code() int { return e.code }

func errBadRequest(format string, args ...any) error {
	return &apiError{code: CodeBadRequest, msg: fmt.Sprintf(format, args...)}
}

func errUnauthorized(format string, args ...any) error {
	return &apiError{code: CodeUnauthorized, msg: fmt.Sprintf(format, args...)}
}

func errForbidden(format string, args ...any) error {
	return &apiError{code: CodeForbidden, msg: fmt.Sprintf(format, args...)}
}

func errNotFound(format string, args ...any) error {
	return &apiError{code: CodeNotFound, msg: fmt.Sprintf(format, args...)}
}

func errConflict(format string, args ...any) error {
	return &apiError{code: CodeConflict, msg: fmt.Sprintf(format, args...)}
}

func errInsufficient(format string, args ...any) error {
	return &apiError{code: CodeInsufficientBalance, msg: fmt.Sprintf(format, args...)}
}

func errNoNode(format string, args ...any) error {
	return &apiError{code: CodeNoNodeAvailable, msg: fmt.Sprintf(format, args...)}
}

func errSessionState(format string, args ...any) error {
	return &apiError{code: CodeSessionState, msg: fmt.Sprintf(format, args...)}
}

func writeJSON(w http.ResponseWriter, httpStatus, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(response{Code: code, Msg: msg, Data: data})
}

// writeOK 返回成功响应。
func writeOK(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, CodeOK, "ok", data)
}

// writeErr 按错误码推导 HTTP 状态并返回错误响应。
func writeErr(w http.ResponseWriter, code int, msg string) {
	status := code / 100
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, code, msg, nil)
}

// respondError 把 handler/事务返回的错误转换为统一响应；非 apiError 记录日志并隐藏细节。
func respondError(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeErr(w, ae.code, ae.msg)
		return
	}
	logx.Errorf("请求处理失败: %v", err)
	writeErr(w, CodeInternal, "服务器内部错误")
}

// decodeJSON 解码请求体，限制 1 MiB，空请求体给出明确提示。
func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errBadRequest("请求体为空")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return errBadRequest("请求体为空")
		}
		return errBadRequest("请求体不是合法 JSON: %v", err)
	}
	return nil
}

// yuan 仅用于错误提示里的金额展示，所有计算仍以分（int64）进行。
func yuan(cents int64) string {
	return fmt.Sprintf("¥%.2f", float64(cents)/100)
}

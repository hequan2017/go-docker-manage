package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/zeromicro/go-zero/core/logx"
)

// 统一响应格式与业务错误码，与控制面 cloudgame/docs/control-api.md 保持一致。
const (
	// CodeOK 成功。
	CodeOK = 0
	// CodeBadRequest 参数错误。
	CodeBadRequest = 40000
	// CodeUnauthorized 缺少或错误的共享令牌。
	CodeUnauthorized = 40100
	// CodeNotFound 资源不存在。
	CodeNotFound = 40400
	// CodeConflict 状态冲突。
	CodeConflict = 40900
	// CodePoolFull 虚拟机池已满。
	CodePoolFull = 40902
	// CodePoolNotConfigured 请求的镜像/游戏池未配置或正在 draining。
	CodePoolNotConfigured = 40903
	// CodeVMBusy 虚拟机正在创建/重置。
	CodeVMBusy = 40904
	// CodePreconditionFailed 缺少启动 guest agent 的前置条件（例如 guest 凭据）。
	CodePreconditionFailed = 41200
	// CodeInternal 服务器内部错误（含 Hyper-V 操作失败）。
	CodeInternal = 50000
	// CodeGatewayTimeout 等待 guest 内操作超时。
	CodeGatewayTimeout = 50400
)

type response struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

func writeJSON(w http.ResponseWriter, httpStatus, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(response{Code: code, Msg: msg, Data: data})
}

func writeOK(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, CodeOK, "ok", data)
}

func writeAccepted(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusAccepted, CodeOK, "accepted", data)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	status := code / 100
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, code, msg, nil)
}

func respondError(w http.ResponseWriter, err error) {
	if err == nil {
		writeErr(w, CodeInternal, "服务器内部错误")
		return
	}
	var ae *apiError
	if errors.As(err, &ae) {
		writeErr(w, ae.code, ae.msg)
		return
	}
	logx.Errorf("请求处理失败: %v", err)
	// 节点接口只在内网给控制面/运维使用，保留具体错误（含 PowerShell 输出）便于排障。
	writeErr(w, CodeInternal, "虚拟机操作失败："+err.Error())
}

// apiError 携带业务错误码，handler 用它区分 400/404/409。
type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func errBadRequest(format string, args ...any) error {
	return &apiError{code: CodeBadRequest, msg: fmt.Sprintf(format, args...)}
}

func errNotFound(format string, args ...any) error {
	return &apiError{code: CodeNotFound, msg: fmt.Sprintf(format, args...)}
}

func errConflict(code int, format string, args ...any) error {
	return &apiError{code: code, msg: fmt.Sprintf(format, args...)}
}

func errPreconditionFailed(format string, args ...any) error {
	return &apiError{code: CodePreconditionFailed, msg: fmt.Sprintf(format, args...)}
}

func errInternal(format string, args ...any) error {
	return &apiError{code: CodeInternal, msg: fmt.Sprintf(format, args...)}
}

func errGatewayTimeout(format string, args ...any) error {
	return &apiError{code: CodeGatewayTimeout, msg: fmt.Sprintf(format, args...)}
}

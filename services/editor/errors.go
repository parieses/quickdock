package editor

import (
	"errors"

	"quickdock/internal/logger"
	"quickdock/services"
)

// 错误码。前端按 code 决定弹哪个对话框、显示哪类文案，不要匹配 msg 文本——
// msg 是给人看的中文，随时会改；code 是唯一的稳定契约。
const (
	CodeInvalidInput   = "editor_invalid_input"
	CodeNotGranted     = "editor_not_granted"
	CodeNotFound       = "editor_not_exist"
	CodeIsDir          = "editor_is_dir"
	CodeNotRegular     = "editor_not_regular"
	CodeBinary         = "editor_binary"
	CodeChanged        = "editor_changed"
	CodeLocked         = "editor_locked"
	CodeReadFailed     = "editor_read_failed"
	CodeWriteFailed    = "editor_write_failed"
	CodeExists         = "editor_exists"
	CodeMoveFailed     = "editor_move_failed"
	CodeDeleteFailed   = "editor_delete_failed"
	CodeDBUnavailable  = "editor_db_unavailable"
	CodeAIFailed       = "editor_ai_failed"
	CodeAIUnavailable  = "editor_ai_unavailable"
	CodeWindowNotReady = "editor_window_not_ready"
	CodeInternal       = "editor_internal"
)

// aiUnavailableMsg 是「没有可用 AI 档案」时的统一文案（aiedit / complete 共用）。
// 前端按 CodeAIUnavailable 分支，不匹配 msg，但两处措辞仍需一致。
const aiUnavailableMsg = "AI 能力不可用：先在设置里配置一个 AI 档案"

// Error 带错误码的业务错误。
//
// 不用 fmt.Errorf("...%w") 拼字符串：保存冲突要连带回磁盘上的 digest/modTime/size，
// 前端才能弹出「重载 / 覆盖 / 看差异」而不是一句「保存失败」。
type Error struct {
	Code string
	Msg  string
	Data map[string]interface{}
}

func (e *Error) Error() string { return e.Msg }

func newErr(code, msg string) *Error {
	return &Error{Code: code, Msg: msg}
}

// wrapErr 把底层错误并进文案。底层错误只用于日志与人工排查，
// 不单独往上透传——前端拿到的仍是稳定的 code。
func wrapErr(code, msg string, err error) *Error {
	if err == nil {
		return &Error{Code: code, Msg: msg}
	}
	return &Error{Code: code, Msg: msg + "：" + err.Error()}
}

func fail(code, msg string) *services.ApiResult {
	r := services.FailMsg(msg)
	r.Data = map[string]interface{}{"errorCode": code}
	return r
}

func failWith(code, msg string, extra map[string]interface{}) *services.ApiResult {
	r := services.FailMsg(msg)
	data := make(map[string]interface{}, len(extra)+1)
	data["errorCode"] = code
	for k, v := range extra {
		data[k] = v
	}
	r.Data = data
	return r
}

// failErr 把内部错误收敛成 ApiResult；未知错误按 internal 兜底，
// 避免把「磁盘满了」这类系统错误直接当成业务错误码抛给前端。
func failErr(err error) *services.ApiResult {
	var e *Error
	if errors.As(err, &e) {
		return failWith(e.Code, e.Msg, e.Data)
	}
	return fail(CodeInternal, err.Error())
}

// failAI 把 AI 上游失败收敛成稳定错误码：底层报文（HTTP 状态、网关返回、超时）
// 只写日志，不往前端透传——用户看到的是一句能行动的话，排查靠日志里的记录。
func failAI(err error) *services.ApiResult {
	logger.E("[editor] AI 调用失败: %v", err)
	return fail(CodeAIFailed, "AI 调用失败，请稍后重试")
}

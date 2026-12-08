// 周复盘的数据形状。
//
// 后端 services/dashboard/review.go 的 WeeklyReview 按 json tag 原样回传（ApiResult.Data
// 是 interface{}，Wails 不生成模型），所以这份 interface 必须与那边逐字段对齐；
// 字段名改动要两边一起改，否则前端拿到的是 undefined 而不是报错。

export interface ReviewFocusTop {
  title: string
  minutes: number
  sessions: number
}

export interface WeeklyReview {
  from: string
  to: string
  days: number

  todosDone: number
  todosCreated: number

  focusMinutes: number
  focusSessions: number
  focusTop: ReviewFocusTop[]

  aiRequests: number
  aiTokens: number
  aiCost: number

  scriptRuns: number
  scriptFailed: number

  scheduleRuns: number
  scheduleFailed: number

  monitorAlerts: number

  feedNew: number
  feedUnread: number

  notesNew: number
  linksNew: number
}

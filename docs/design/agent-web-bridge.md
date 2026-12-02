# Web/Desktop App ↔ Agent Client 양방향 연동 아키텍처 검토

> **상태**: 검토 및 설계 초안 (`trace-agent` 확장 로드맵)  
> **참고 PoC**:
> - `/Users/wm-it-25_0220/Work/github/study/projects/claude-worker-poc`
> - `/Users/wm-it-25_0220/Work/github/study/projects/desktop-contract-bridge` (`06-agent-interface.md`, `07-agent-ui-prior-art.md`)
> - `/Users/wm-it-25_0220/Work/github/study/projects/agentbridge/agentbridge-final-decision.md`

---

## 1. `/Users/wm-it-25_0220/Work/github/study` 내 PoC 분석 요약

### 1.1 `claude-worker-poc` — 웹 UI에서 에이전트 CLI 연결 및 실행
`claude-worker-poc`은 브라우저 UI에서 **공급자 드롭다운(`claude` / `codex`) + 연결(`#connect`) 버튼**으로 로컬 에이전트 세션을 웹과 연결하고, 비동기 LLM 작업을 스트리밍으로 실행하는 PoC입니다.

| 구성 요소 | PoC 파일 | 핵심 메커니즘 |
| :--- | :--- | :--- |
| 웹 UI & 연결 버튼 | `public/index.html`, `public/app.js` | 공급자 선택(`claude`/`codex`), 연결 상태 조회(`GET /v1/connections/:provider`), 연결 요청(`POST /v1/connections/:provider`), `EventSource` SSE 스트리밍 |
| CLI 인증·연결 계층 | `src/browser-connections.js` | `claude auth status --json` / `claude auth login --console`, `codex login status` / `codex login` 등 로컬 OAuth CLI 세션 재사용 |
| HTTP & 세션 쿠키 | `src/browser-http.js`, `src/http-server.js` | `HttpOnly; SameSite=Strict` 쿠키 기반 인증, `POST /v1/browser-jobs` 작업 생성 및 `GET /v1/browser-jobs/:id/events` SSE 델타 전달 |
| 영속 큐 & 상태 저장 | `src/browser-store.js`, `db/migrations/002_browser_jobs.sql` | `browser_job`, `browser_job_delta` 테이블과 `FOR UPDATE SKIP LOCKED` 기반 안전 워커 소비 |
| 런타임 워커 | `src/browser-worker.js` | Claude Agent SDK `query({ resume })` 및 `codex app-server --listen stdio://` JSON-RPC (`thread/start`, `thread/resume`, `turn/start`) |
| 격리·안전 장치 | `architecture.md` | 읽기 전용 허용 도구 제한 및 작업 디렉터리(cwd) 샌드박스 |

> [!NOTE]
> `study/projects` 전체 검색 기준 **`antigravity` CLI 연동 구현은 아직 PoC에 포함되어 있지 않았습니다.** (`claude`와 `codex`만 구현됨)

### 1.2 `desktop-contract-bridge` — 에이전트의 앱 데이터 읽기 및 UI 제어 계약
`06-agent-interface.md` 및 `07-agent-ui-prior-art.md`는 에이전트 클라이언트가 DOM 셀렉터나 화면 좌표에 의존하지 않고 앱을 안전하게 읽고 제어하기 위한 **선언적 UI 계약 모델**을 정의합니다.

- **선언적 인터페이스 (`<Readable field="...">`, `<Action call="...">`)**: UI 컴포넌트가 직접 읽을 수 있는 상태 필드와 호출 가능한 액션을 명시적으로 노출합니다.
- **세대 번호(`Generation` / ETag) 핸드셰이크**: UI 상태가 전환되면 세대 번호가 증가하며, 에이전트가 오래된(stale) 상태 기준으로 액션을 호출하면 거부(Conflict)해 오작동을 방지합니다.
- **사용자 입력 우선 락(Human-priority Lock) & 비가역 액션 플래그**: 사용자가 화면을 조작 중일 때 에이전트 제어를 양보하고, 파괴적/비가역적 작업에는 확인 플래그를 둡니다.
- **WebMCP(`navigator.modelContext` / `navigator.registerTool()`) 평가**: 브라우저 런타임에서 웹앱이 직접 MCP 스타일 도구를 등록해 에이전트와 통신하는 표준 패턴과 정합됩니다.

### 1.3 `agentbridge` — CLI 어댑터 격리 경계
`agentbridge-final-decision.md`는 Go 기반 로컬 브리지 데몬이 각 에이전트 CLI(`cliwrap`)의 stdio/JSON-RPC/플래그 차이를 흡수하고, 상위 UI나 분석 앱에는 일관된 로컬 소켓/HTTP/MCP 경계만 노출하는 **어댑터 분리 원칙**을 제시합니다.

---

## 2. `trace-agent` 적용을 위한 양방향 아키텍처 설계

`trace-agent`는 이미 `Claude Code`, `Codex`, `Antigravity CLI`의 세션 파일을 수집·정규화(`internal/usage/*`)하고 있으므로, 위 PoC들의 장점을 결합하여 **두 방향의 데이터 흐름**을 추가할 수 있습니다.

```mermaid
flowchart LR
  subgraph Web["Trace Agent UI (React / Wails WKWebView)"]
    BTN["연결 버튼 & 프롬프트 분석 패널"]
    STATE["UI View / Route / Filter + Generation"]
    CONTRACT["WebMCP / Readable-Action Registry"]
  end

  subgraph Bridge["Go Local Bridge (desktop + internal/agentbridge)"]
    CONN["Connection Manager\n(auth status / login)"]
    ADAPTERS["Client Runtime Adapters\n(Claude / Codex / Antigravity)"]
    MCP["Local MCP & HTTP/SSE Server"]
    SQLITE[("SQLite Job & Delta Store\n(WAL)")]
  end

  subgraph Clients["Agent CLI Runtimes"]
    CLAUDE["Claude Code CLI / SDK\n(--resume / stream-json)"]
    CODEX["Codex CLI App Server\n(stdio JSON-RPC)"]
    AGY["Antigravity CLI (agy)\n(conversation API / headless)"]
  end

  BTN -->|"1. Connect / Run Analysis"| CONN
  CONN --> ADAPTERS
  ADAPTERS <--> CLAUDE & CODEX & AGY
  ADAPTERS --> SQLITE
  SQLITE -->|"2. Delta Events (Wails IPC / SSE)"| BTN

  Clients <-->|"3. MCP Tool Calls (get_session, navigate, attach_insight)"| MCP
  MCP <-->|"4. State Read & Action w/ Generation Check"| CONTRACT
  CONTRACT <--> STATE
```

---

## 3. 방향 A: 앱(웹) → 에이전트 클라이언트 연결 및 세션 분석 실행

사용자가 UI의 **"연결(Connect)" 버튼**을 눌러 특정 클라이언트(`Claude Code` / `Codex` / `Antigravity`)와 연동하고, 현재 보고 있는 세션이나 비효율 패턴 데이터를 에이전트에게 넘겨 LLM 분석 결과를 스트리밍으로 돌려받는 흐름입니다.

### 3.1 클라이언트별 런타임 어댑터 설계 (`internal/agentbridge`)
공통 Go 인터페이스(`ProviderAdapter`) 뒤로 3개 클라이언트를 동일한 수명주기(`Status`, `Connect`, `RunTurn`, `StreamDelta`)로 추상화합니다.

1. **Claude Code 어댑터**
   - **연결/인증 확인**: `claude auth status --json` 실행 → 미인증 시 `claude auth login --console` 플로우 트리거
   - **실행/재개**: `claude -p ... --output-format stream-json --verbose --resume <sessionID>` 또는 Claude Agent SDK 브리지 워커 호출
2. **Codex 어댑터**
   - **연결/인증 확인**: `codex login status` → 미인증 시 `codex login` 안내
   - **실행/재개**: `codex app-server --listen stdio://` 상주 프로세스 관리 및 JSON-RPC(`thread/resume`, `turn/start`)로 델타 이벤트 수신
3. **Antigravity CLI (`agy`) 어댑터**
   - **세션 연계**: `internal/usage`가 인덱싱한 Antigravity 대화 ID/메타데이터와 로컬 Antigravity CLI/HTTP API를 매핑 (`antigravity` PoC 공백 보완)
   - **연결 확인 & 실행**: 로컬 `agy` 실행 가능 여부 및 인증 상태를 점검하고, 대화 재개/헤드리스 프롬프트 실행 또는 로컬 대화 API(`conversations` 엔드포인트)로 분석 요청 전달

### 3.2 데스크톱 환경에 맞춘 경량 잡 큐
`claude-worker-poc`은 서버 환경이라 Postgres `FOR UPDATE SKIP LOCKED`를 썼으나, `trace-agent`는 로컬 Wails 데스크톱 앱이므로 다음 구조가 적합합니다.
- **저장소**: 기존 `activity.sqlite` 또는 전용 SQLite(WAL 모드)에 `analysis_job`, `analysis_delta` 테이블 추가 (단일 Writer 직렬화 고루틴)
- **실시간 전달**:
  - **Wails 네이티브 앱**: `wruntime.EventsEmit(ctx, "agent:delta", ...)` IPC 이벤트 푸시
  - **로컬 브라우저/프리뷰 모드**: `claude-worker-poc`과 동일한 `GET /v1/agent-jobs/:id/events` SSE 스트림 + `127.0.0.1` 바인딩 / 일회용 부트스트랩 토큰 검증(`transport.Server.Ticket` 재사용)

---

## 4. 방향 B: 에이전트 클라이언트 → 앱(웹) 데이터 읽기·UI 제어·LLM 결과 반영

에이전트 클라이언트가 MCP 클라이언트로서 `trace-agent`의 데이터를 조회해 LLM으로 분석한 뒤, **구조화된 인사이트 결과나 UI 탐색 액션을 다시 웹/앱에 반영**하는 양방향 루프입니다.

### 4.1 노출 인터페이스: Local MCP + WebMCP 하이브리드
1. **데이터 읽기 도구 (`Readable` → MCP Resources / Read Tools)**
   - `trace_get_view_context`: 현재 UI 라우트(`#sessions`, `#session/<id>` 등), 필터(`days`, `client`, `project`), **`uiGeneration` 세대 번호** 반환
   - `trace_read_session_bundle`: 민감 정보/본문 제외(또는 권한 허가 범위 내) 세션 요약, 도구 실패율, 토큰 흐름, 타임라인 이벤트 JSON 반환
   - `trace_query_usage_patterns`: 반복 에러 루프, 높은 컨텍스트 압축 빈도, 비효율적 도구 호출 패턴 조회
2. **UI 제어 및 결과 기록 도구 (`Action` → MCP Tools)**
   - `trace_navigate_view(target, expectedGeneration)`: UI를 특정 세션/인사이트 화면으로 전환 (`SessionDetail` 이동, 타임라인 시점 하이라이트)
   - `trace_attach_llm_report(sessionId, reportMarkdown, findings[], expectedGeneration)`: 에이전트가 분석한 **습관/개선점/디버깅 리포트**를 앱 DB에 저장하고, UI가 해당 세션의 `Insights`·`SessionDetail` 패널에 즉시 렌더링

### 4.2 안전성 및 경쟁 상태 방지 규약 (`desktop-contract-bridge` 반영)
- **Generation 기반 낙관적 동시성 제어**: 사용자가 `Session A`에서 `Session B`로 이동하거나 뒤로가기를 누르면 프론트엔드의 `uiGeneration`이 증가합니다. 이전 세대 번호를 들고 들어온 에이전트의 `navigate` / `apply_filter` 액션은 `409 Conflict`로 거부하여 엉뚱한 화면 클릭을 원천 차단합니다.
- **읽기 전용 샌드박스 원칙 (`claude-worker-poc` 반영)**: 앱 → 에이전트 분석 세션에서는 파일 수정 도구(`Edit`, `Write`, 임의 `Bash`)를 비활성화하고 읽기 전용 진단 컨텍스트만 허용합니다.
- **사용자 입력 우선(Human Priority)**: 사용자가 폼 입력, 필터 조작, 뒤로/앞으로 네비게이션을 수행한 직후 일정 유예 시간 동안은 에이전트 발(發) 자동 화면 전환을 보류하고 데이터 저장만 수행합니다.

---

## 5. 단계적 도입 로드맵

1. **Phase 1 (Read-Only MCP + Connect 상태 UI)**: Settings 화면에 Claude/Codex/Antigravity CLI 연결 상태 배지 및 연결 버튼을 추가하고, `trace-agent` 세션 요약 데이터를 읽는 로컬 MCP 읽기 도구를 제공합니다.
2. **Phase 2 (Web → Agent 단방향 분석 스트리밍)**: `SessionDetail` 및 `Insights`에 **"이 세션 LLM으로 심층 분석"** 버튼을 추가하여 SQLite 잡 큐 + Wails Event/SSE 델타 스트리밍을 연결합니다.
3. **Phase 3 (Agent → App 양방향 계약 제어)**: `history.ts`의 네비게이션 상태와 연동된 `uiGeneration` 토큰을 도입해, 에이전트가 직접 관련 세션/타임라인으로 화면을 안내하고 분석 리포트를 UI에 기록하는 양방향 루프를 완성합니다.

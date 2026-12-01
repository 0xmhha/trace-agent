# 멀티 클라이언트(Claude Code · Antigravity CLI · Codex) 세션 추적 및 LLM 디버깅 리팩토링 문서

이 문서는 `trace-agent`를 **Claude Code**, **Antigravity CLI**, **Codex**의 다중 에이전트 세션에서 LLM과 에이전트 클라이언트 간 입출력(Input/Output), 실행 명령어, 도구 호출 및 응답 전달 상태(`Delivery`)를 추적·디버깅하고, 세션과 연결된 사용자 습관·문제점·비효율 패턴을 진단하도록 확장한 아키텍처 리팩토링 설계 및 검증 결과를 정리한다.

---

## 목차

1. [현재 프로젝트의 구조적 문제점](#1-현재-프로젝트의-구조적-문제점)
2. [리팩토링에 따른 개선된 구조](#2-리팩토링에-따른-개선된-구조)
3. [리팩토링에 따른 구조의 각종 Diagram](#3-리팩토링에-따른-구조의-각종-diagram)
4. [수정 작업 핵심 코드의 요약 정리](#4-수정-작업-핵심-코드의-요약-정리)
5. [리팩토링이 성공적으로 처리되었음을 검증하는 시나리오](#5-리팩토링이-성공적으로-처리되었음을-검증하는-시나리오)

---

## 1. 현재 프로젝트의 구조적 문제점

리팩토링 이전의 사용 분석 및 세션 디버깅 파이프라인(`internal/usage`, `cmd/trace-usage`, `desktop`)에는 다음과 같은 6가지 구조적 한계가 있었다.

| 구분 | 기존 구조의 한계 | 디버깅 및 확장성 관점의 영향 |
|---|---|---|
| **1. 단일 클라이언트 종속** | `desktop/usage.go`와 `cmd/trace-usage`가 `~/.claude/projects` 경로 및 `transcript.Scan` / `timeline.Read`에만 직접 결합됨 | Antigravity CLI(`brain/<id>/.system_generated/logs/transcript_full.jsonl`)와 Codex(`sessions/YYYY/MM/DD/rollout-*.jsonl`) 세션을 수집하거나 타임라인으로 열람할 수 없음 |
| **2. 단일 폴더(`cfg.Root`) 전제** | `service.Config.Root`와 SQLite 스키마(`v2`)가 단일 디렉터리만 가정하고 상대 경로만 키로 저장함 | 3개 클라이언트의 기본 세션 폴더를 동시에 감시할 수 없고, 사용자가 디버깅을 위해 **특정 폴더(`Custom Folder`)**를 선택해 분석할 수 없음 |
| **3. 응답 전달(`Delivery`) 상태 추적 부재** | `tool_call`과 `tool_result`가 개별 이벤트로만 취급되어 호출 행에서 최종 응답 도달 여부를 알기 어려움 | 도구 타임아웃, MCP 서버 연결 끊김, 턴 강제 종료로 인한 **응답 미전달(`pending`)**, **출력 잘림(`truncated`)**, **고아 결과(`orphan`)**를 즉시 판별하기 어려움 |
| **4. 셸 명령어 해석의 편중** | 셸 프로그램 추출 로직이 Claude의 `Bash` 도구 이름에만 종속되어 있음 | Antigravity `run_command`나 Codex `exec_command`(`zsh -lc '...'` 래퍼 포함)에서 실행한 실제 명령어(`$ command`)와 외부 프로그램 통계를 확인 불가 |
| **5. 세션과 단절된 인사이트** | `tool-error-rate`, `mcp-server-error-rate`, `bash-instead-of-tools` 등이 전체 기간 수치만 보여 주고 원인 세션 ID(`SessionIDs`)를 연결하지 않음 | 문제 패턴이 발견되어도 어느 세션의 어떤 프롬프트에서 비롯되었는지 역추적할 수 없으며, 재시도 루프나 과도하게 넓은 프롬프트 습관을 진단하지 못함 |
| **6. 다중 세션 UI 탐색 한계** | 클라이언트/폴더 단위 필터가 없고, 세션 상세 화면 내에 해당 세션 고유의 진단 요약이나 실행 명령어 인라인 프리뷰가 없음 | 세션 수가 많아질수록 대시보드 → 세션 목록 → 세션 상세로 이어지는 단계적 디버깅(Progressive Disclosure) 동선이 끊김 |

---

## 2. 리팩토링에 따른 개선된 구조

Clean Code 원칙(단일 책임 SRP, 개방-폐쇄 OCP, 의존성 역전 DIP)과 기존 보안 불변식(`os.OpenRoot` 디렉터리 경계 격리, 심볼릭 링크/FIFO 차단, 시크릿 마스킹, 원문 미저장 원칙)을 유지하면서 전체 파이프라인을 **6계층 아키텍처**로 개선했다.

### 2.1 핵심 설계 결정

1. **플러그형 프로바이더 전략 (`internal/usage/provider`)**
   - `Adapter` 인터페이스(`Client()`, `Scan()`, `Timeline()`)를 정의하고 `claude`, `antigravity`, `codex` 어댑터를 레지스트리에 등록했다.
   - **포맷 자동 감지(`ClientAuto`)**: 사용자가 임의의 특정 폴더를 지정하더라도 JSONL 첫 유효 레코드의 구조 시그니처(`step_index`/`PLANNER_RESPONSE`, `session_meta`/`response_item`, `sessionId`/`message`)를 판별해 알맞은 어댑터로 자동 라우팅한다.
2. **멀티 루트 경로 네임스페이스 및 기본/특정 폴더 통합 관리 (`internal/usage/roots.go`, `service`)**
   - 기본 루트 3종(`default:claude`, `default:antigravity`, `default:codex`)을 자동 해석하되, 환경변수(`CLAUDE_CONFIG_DIR`, `ANTIGRAVITY_BRAIN_DIR`, `ANTIGRAVITY_CLI_HOME`, `CODEX_HOME`) 재지정을 모두 존중한다.
   - 기본 주 루트 파일은 기존과 동일한 상대 경로를 유지하여 하위 호환성을 보장하고, 보조 루트 및 사용자 추가 특정 폴더(`custom:<hash>`) 파일은 `<rootID>:/<relSlash>` 형식으로 저장하여 충돌을 원천 방지한다.
   - 보안상 `SourceRoot.Path`는 `json:"-"`로 숨겨 WebView에 OS 계정 경로가 노출되지 않게 하고, 폴더 추가는 오직 네이티브 OS 폴더 선택기(`Bridge.PickUsageRoot`) 또는 명시적 CLI 플래그(`--root`)로만 허용한다.
3. **크로스 클라이언트 셸 언래핑 & 도구 응답 전달(`DeliveryState`) 검증 (`internal/usage/shell.go`, `service/timeline.go`)**
   - `Bash`, `run_command`, `exec_command`, `shell`, `shell_command`, `local_shell_call`을 모두 셸 도구로 통합 분류하고 `/bin/zsh -lc '...'` 및 `bash -c "..."` 래퍼를 벗겨 실제 명령어와 프로그램 이름을 추출한다.
   - 타임라인 페이지 커서의 불변성(Page-invariance)을 훼손하지 않기 위해 파서는 순수 스트림 상태를 유지하고, 서비스 계층(`enrichToolDeliveries`)에서 SQLite의 전체 세션 `ToolDeliveries` 결과를 결합하여 페이지 경계 너머에 결과가 있는 호출까지 정확히 `delivered` / `error` / `pending` / `truncated` / `orphan`으로 판정한다.
4. **SQLite 스키마 v3 및 무손실 자동 마이그레이션 (`internal/usage/db`)**
   - `file_cursor`, `session`, `session_stream`, `prompt`, `model_call`, `tool_call`, `hook_run`, `compaction`, `subagent` 테이블에 `root_id`, `client` 컬럼과 복합 인덱스를 추가했다.
   - 기존 `v1`/`v2` 데이터베이스 열기 시 `ALTER TABLE` 기반 멱등 마이그레이션을 수행해 기존 수집 데이터를 보존한다.
5. **세션 연결형 디버깅 및 바이브 코딩 습관 인사이트 확장 (`internal/usage/insight`)**
   - 기존 도구/MCP/셸 규칙에 `ToolSessions` 및 `ProgramSessions` 역추적 맵을 주입해 문제 발생 세션(`SessionIDs`, 최대 5개 상위 세션)을 직접 연결한다.
   - 신규 규칙 3종을 추가하여 총 **16개 로컬 규칙**을 운영한다:
     - `unanswered-tool-calls` (`reliability`): 응답이 전달되지 않은 도구 호출(`ToolPending >= 1`)과 영향받은 세션을 탐지.
     - `high-error-session` (`reliability`): 단일 세션 내 반복 도구 실패(호출 8회 이상 중 실패 4회 이상 및 실패율 30% 이상) 재시도 루프를 탐지.
     - `broad-prompt-churn` (`workflow`): 프롬프트 1회당 평균 25회 이상의 도구 탐색을 유발하는 모호한 프롬프트 패턴을 진단.
6. **단계적 정보 제공(Progressive Disclosure) UI (`desktop/frontend/src/usage`)**
   - **공통 상단 툴바**: 기간 · 클라이언트(`전체` / `Claude Code` / `Antigravity CLI` / `Codex`) · 세션 폴더(다중 루트 활성 시) · 프로젝트 필터를 URL 해시와 동기화한다.
   - **1단계 — 대시보드**: 핵심 KPI 8종 유지 + **클라이언트별 사용 및 응답 전달 현황 카드**에서 클라이언트별 세션·프롬프트·토큰·도구 호출·실패·응답 미전달 건수를 비교하고 클릭 시 해당 클라이언트 세션 목록으로 이동한다.
   - **2단계 — 세션 목록**: 클라이언트 배지, 실패율 배지, **미전달(`미전달 N건`) 경고 배지**로 수많은 세션 중 문제 세션을 즉시 식별한다.
   - **3단계 — 세션 상세**: 헤더 클라이언트 메타데이터 및 전달 완료/미전달 힌트 + **이 세션의 진단 및 사용 습관 분석 카드**(`SessionDetail.Insights`) + 타임라인 내 **`$ command` 실행 명령어 블록**, **응답 전달 상태 배지**, **`오류만 보기`(미전달 호출 포함) 필터**를 제공한다.
   - **수집 설정**: 기본 3대 클라이언트 폴더의 감지 상태·수집 스위치 제어 및 **특정 폴더 선택(`PickUsageRoot`)·세션 바로 보기·제거**를 지원한다.

### 2.2 패키지별 책임 요약

| 계층 | 패키지 / 경로 | 핵심 역할 |
|---|---|---|
| Domain Contract | `internal/usage` (`record.go`, `api.go`, `roots.go`, `shell.go`) | 클라이언트/루트/전달 상태 타입, 기본 경로 해석, 셸 래퍼 언래핑, 시크릿 마스킹 |
| Provider Strategy | `internal/usage/provider` (`provider.go`, `discover.go`, `antigravity.go`, `codex.go`) | 클라이언트별 디렉터리 탐색, 포맷 자동 감지(`ClientAuto`), 스트림 스캔 및 타임라인 리더 |
| Storage (SQLite v3) | `internal/usage/db` (`schema.sql`, `db.go`, `ingest.go`, `overview.go`, `sessions.go`, `tools.go`, `settings.go`) | 멀티 루트/클라이언트 영속화, 증분 오프셋 관리, 전달 상태 및 세션 역추적 질의 |
| Application Service | `internal/usage/service` (`service.go`, `scan.go`, `timeline.go`, `handle.go`, `ports.go`) | 멀티 루트 주기적 스캔, `os.OpenRoot` 보안 열기, 타임라인 전달 상태 보강, RPC 디스패치 |
| Insight Engine | `internal/usage/insight` (`evaluate.go`, `rules_debugging.go`, `rules_tools.go`, `rules_workflow.go`) | 16개 로컬 진단 규칙 평가(한/영 다국어), 세션 연결형 습관·오류·미전달 분석 |
| CLI & Desktop UI | `cmd/trace-usage`, `desktop`, `desktop/frontend/src/usage` | CLI 리포트 출력, Wails 네이티브 동의/폴더 피커 브리지, 3단계 React 디버깅 UI |

---

## 3. 리팩토링에 따른 구조의 각종 Diagram

### 3.1 전체 시스템 데이터 흐름도 (Flowchart)

```mermaid
flowchart TD
    subgraph Roots["세션 폴더 계층 (Default & Custom Folders)"]
        C_ROOT["Claude 기본 폴더 (~/.claude/projects)"]
        A_ROOT["Antigravity 기본 폴더 (~/.gemini/antigravity-cli/brain)"]
        X_ROOT["Codex 기본 폴더 (~/.codex/sessions)"]
        U_ROOT["사용자 지정 특정 폴더 (Custom Folder)"]
    end

    subgraph Provider["Provider 어댑터 계층 (internal/usage/provider)"]
        DISC["Discover (규칙 기반 탐색 & 중복 로그 제외)"]
        AUTO["DetectClient (JSONL 시그니처 자동 판별)"]
        AD_C["claudeAdapter"]
        AD_A["antigravityAdapter"]
        AD_X["codexAdapter"]
    end

    subgraph Engine["서비스 · 저장소 · 인사이트 계층"]
        SVC["service.Service (멀티 루트 스케줄러 & os.OpenRoot 격리)"]
        SQLITE["db.Store (SQLite v3: usage.sqlite)"]
        INS["insight.Evaluate (16개 신뢰성·비용·습관 규칙)"]
    end

    subgraph UI["CLI 및 데스크톱 단계적 디버깅 UI"]
        CLI["cmd/trace-usage (--client / --root)"]
        BRG["desktop.Bridge (동의 게이팅 & PickUsageRoot)"]
        V1["1단계: 대시보드 (전체 KPI + 클라이언트별 전달 현황)"]
        V2["2단계: 세션 목록 (클라이언트·폴더 필터 + 미전달 배지)"]
        V3["3단계: 세션 상세 (세션 진단 카드 + 명령어·응답 전달 타임라인)"]
        V4["수집 설정 (기본 폴더 스위치 + 특정 폴더 추가/제거)"]
    end

    C_ROOT & A_ROOT & X_ROOT & U_ROOT --> DISC --> AUTO
    AUTO --> AD_C & AD_A & AD_X
    AD_C & AD_A & AD_X --> SVC
    SVC <--> SQLITE
    SQLITE --> INS --> SVC
    SVC --> CLI
    SVC <--> BRG
    BRG --> V1 --> V2 --> V3
    BRG --> V4
```

### 3.2 핵심 컴포넌트 클래스 구조도 (Class Diagram)

```mermaid
classDiagram
    class Adapter {
        <<interface>>
        +Client() AgentClient
        +Scan(r Reader, in ScanInput) Batch
        +Timeline(r ReadSeeker, req TimelineRequest) TimelinePage
    }

    class claudeAdapter {
        +Client() AgentClient
        +Scan(r Reader, in ScanInput) Batch
        +Timeline(r ReadSeeker, req TimelineRequest) TimelinePage
    }

    class antigravityAdapter {
        +Client() AgentClient
        +Scan(r Reader, in ScanInput) Batch
        +Timeline(r ReadSeeker, req TimelineRequest) TimelinePage
        -normalizeAgyStep(step agyStep)
        -parseAgyToolArgs(name string, raw RawMessage)
        -parseAgyResultMeta(step agyStep)
    }

    class codexAdapter {
        +Client() AgentClient
        +Scan(r Reader, in ScanInput) Batch
        +Timeline(r ReadSeeker, req TimelineRequest) TimelinePage
        -unwrapRolloutLine(trimmed bytes)
        -parseCodexFuncArgs(name string, args string)
    }

    class RootStore {
        <<interface>>
        +UpsertCustomRoot(ctx Context, root CustomRoot) error
        +RemoveCustomRoot(ctx Context, rootID string) error
        +SetRootEnabled(ctx Context, rootID string, enabled bool) error
    }

    class SessionEnricher {
        <<interface>>
        +StreamClient(ctx Context, sessionID string, agentID string)
        +ToolDeliveries(ctx Context, sessionID string)
        +ToolSessions(ctx Context, q Query)
    }

    class Service {
        +ScanOnce(ctx Context) error
        +AddCustomRoot(ctx Context, path string, label string, client AgentClient) Status
        +Handle(ctx Context, method string, params RawMessage) RawMessage
    }

    Adapter <|.. claudeAdapter
    Adapter <|.. antigravityAdapter
    Adapter <|.. codexAdapter
    Service --> Adapter : dispatches
    Service --> RootStore : persists roots
    Service --> SessionEnricher : links delivery & sessions
```

### 3.3 특정 폴더 등록 및 타임라인 전달 검증 시퀀스 (Sequence Diagram)

```mermaid
sequenceDiagram
    actor User as 사용자
    participant View as React UI (Settings / SessionDetail)
    participant Bridge as Wails Bridge (Go)
    participant Svc as usage/service
    participant Prov as usage/provider
    participant Store as SQLite v3 Store

    User->>View: 수집 설정 → "특정 폴더 선택…" 클릭
    View->>Bridge: PickUsageRoot("auto")
    Bridge->>User: OS 네이티브 디렉터리 선택 대화상자 표시
    User-->>Bridge: 분석할 세션 폴더 선택
    Bridge->>Svc: AddCustomRoot(absPath, "~/...", "auto")
    Svc->>Store: UpsertCustomRoot (custom_roots 저장)
    Svc->>Prov: Discover(os.OpenRoot) & Scan(ClientAuto)
    Prov-->>Svc: Batch (SessionPatch, ModelCalls, ToolCalls, ToolResults)
    Svc->>Store: Apply(Batch) (client, root_id, 응답 매칭 갱신)
    Svc-->>View: 최신 Status 반환

    User->>View: 세션 목록 → 디버깅할 세션 클릭
    View->>Bridge: Usage("session", {sessionId, locale})
    Bridge->>Svc: handleSession
    Svc->>Store: SessionDetail + ToolSessions 조회 및 Insight 평가
    Svc-->>View: SessionDetail (연결된 습관·오류 Insights 포함)

    View->>Bridge: Usage("timeline", {sessionId})
    Bridge->>Svc: handleTimeline
    Svc->>Prov: Timeline(os.OpenRoot, streamClient)
    Prov-->>Svc: TimelinePage ($ command, summary 포함)
    Svc->>Store: ToolDeliveries(sessionId) 조회 후 Delivery 결합
    Svc-->>View: TimelinePage (delivered / error / pending / truncated)
    View-->>User: 실행 명령어, 전달 상태 배지, 세션 진단 카드 표시
```

### 3.4 도구 호출 응답 전달 상태 전이도 (State Diagram)

```mermaid
stateDiagram-v2
    [*] --> Invoked : LLM이 tool_call 생성 (Bash / run_command / exec_command / MCP)
    Invoked --> Pending : 스트림 내 매칭되는 tool_result 미도착 (타임아웃 · 연결 끊김 · 중단)
    Invoked --> Error : tool_result 수신 (isError=true 또는 비정상 종료 코드)
    Invoked --> Truncated : tool_result 수신 (정상 실행이나 출력 길이 제한으로 잘림)
    Invoked --> Delivered : tool_result 수신 (정상 응답 전달 완료)
    [*] --> Orphan : 선행 tool_call 없이 단독 tool_result 발견
```

### 3.5 SQLite v3 데이터베이스 스키마 (ER Diagram)

```mermaid
erDiagram
    SETTING {
        text key PK
        text value "consent, window_days, disabled_roots, custom_roots"
    }
    FILE_CURSOR {
        text path PK "rel or rootId:/rel"
        text root_id
        text client
        int offset
        int lines_skipped
    }
    SESSION {
        text session_id PK
        text root_id
        text client "claude | antigravity | codex"
        text project_key
        text project_path
        text title
        int first_at
        int last_at
    }
    SESSION_STREAM {
        text session_id PK
        text agent_id PK
        text root_id
        text client
        text file_path
    }
    MODEL_CALL {
        text session_id PK
        text message_key PK
        text root_id
        text client
        text model
        int input_tokens
        int output_tokens
        int cache_read_tokens
    }
    TOOL_CALL {
        text session_id PK
        text tool_use_id PK
        text root_id
        text client
        text name
        text category
        text target "shell program | mcp server | skill"
        int is_error "NULL(pending) | 0(delivered) | 1(error)"
        int duration_ms
    }

    SESSION ||--o{ SESSION_STREAM : "owns"
    SESSION ||--o{ MODEL_CALL : "records"
    SESSION ||--o{ TOOL_CALL : "tracks"
    FILE_CURSOR ||--o{ SESSION_STREAM : "indexes"
```

---

## 4. 수정 작업 핵심 코드의 요약 정리

### 4.1 도메인 계약, 기본 폴더 해석 및 공통 셸 파서 (`internal/usage`)

- **`internal/usage/record.go` & `internal/usage/api.go`**
  - `AgentClient`(`claude`, `antigravity`, `codex`, `auto`), `SourceRoot`, `CustomRoot`, `DeliveryState`(`delivered`, `error`, `pending`, `truncated`, `orphan`), `ClientUsage`를 정의했다.
  - `TimelineTool`에 언래핑 및 마스킹된 `Command`, 요약 설명 `Summary`, 응답 전달 상태 `Delivery` 필드를 추가하고, `SessionDetail`에 해당 세션과 연결된 `Insights` 슬라이스를 추가했다.
- **`internal/usage/roots.go`**
  - `DefaultClientRoots(getenv, homeDir)`를 통해 Claude Code(`~/.claude/projects`), Antigravity CLI(`~/.gemini/antigravity-cli/brain`, 없을 경우 `~/.gemini/antigravity/brain` 폴백), Codex(`~/.codex/sessions`) 기본 경로를 해석하고 홈 디렉터리를 `~`로 치환한 레이블을 생성한다.
- **`internal/usage/shell.go`**
  - `UnwrapShellCommand`로 `zsh -lc '...'`, `bash -lc "..."`, `sh -c '...'` 래퍼와 앞선 `KEY=VALUE` 환경변수 할당을 벗겨 실제 실행된 명령어와 프로그램 이름을 추출한다.

### 4.2 멀티 클라이언트 프로바이더 (`internal/usage/provider`)

- **`internal/usage/provider/discover.go`**
  - 루트 디렉터리를 `os.Root` 안에서 순회하며 클라이언트별 파일 배치 규칙을 처리한다. 특히 Antigravity CLI 대화 디렉터리에서는 잘리지 않은 `transcript_full.jsonl`이 존재하면 컴팩트 `transcript.jsonl`을 자동 건너뛰어 중복 집계를 막는다.
- **`internal/usage/provider/antigravity.go`**
  - 평면(flat) 스텝과 중첩(nested) 스텝을 `normalizeAgyStep`으로 정규화하고, 컴팩트 로그의 이중 인코딩 문자열 인자를 복원한다.
  - `PLANNER_RESPONSE` 스텝 `S`의 `i`번째 도구 호출이 `S + 1 + i` 스텝의 `GENERIC` 응답과 1:1 대응하는 불변식을 이용해 `agy-step-<S+1+i>` 결정론적 키로 호출과 응답을 무상태(stateless) 매칭한다.
- **`internal/usage/provider/codex.go`**
  - `session_meta`(서브에이전트 `parent_thread_id` 포함), `turn_context`, `event_msg`(`token_count`, `context_compacted`), `response_item`(`function_call`, `custom_tool_call`, `function_call_output`)을 파싱하여 모델 토큰, 명령어, 종료 코드 및 응답 전달 여부를 추출한다.

### 4.3 SQLite v3 스토어 및 멀티 루트 서비스 (`internal/usage/db`, `internal/usage/service`)

- **`internal/usage/db/db.go` & `schema.sql`**
  - 스키마 버전을 `3`으로 올리고 기존 테이블에 `root_id`, `client` 컬럼과 인덱스를 추가하는 자동 마이그레이션을 구현했다.
  - `Overview.Clients`로 클라이언트별 세션/프롬프트/토큰/도구 호출/오류/미전달 건수를 반환하고, `ToolDeliveries`와 `ToolSessions`로 타임라인 전달 상태 및 인사이트 대상 세션 목록을 조회한다.
- **`internal/usage/service/service.go`, `scan.go`, `timeline.go`, `handle.go`**
  - 활성화된 기본 루트 및 커스텀 루트를 순회 스캔하며, 루트 비활성화(`setRootEnabled(false)`)나 제거(`removeCustomRoot`) 시 해당 `root_id`의 파생 수치를 즉시 삭제해 집계의 일관성을 보장한다.
  - `handleTimeline`에서 원본 JSONL을 `os.OpenRoot`로 안전하게 읽어 페이지를 구성한 뒤 `enrichToolDeliveries`로 전체 세션 기준 응답 전달 상태를 보강한다.

### 4.4 세션 연결형 디버깅 & 습관 인사이트 (`internal/usage/insight`)

- **`internal/usage/insight/rules_debugging.go`**
  - `evalUnansweredTools`(`unanswered-tool-calls`): 미전달 도구 호출 건수와 영향받은 세션 ID 목록을 심각도(`warn` / `critical`)와 함께 보고한다.
  - `evalHighErrorSession`(`high-error-session`): 실패율이 높은 세션들을 오류 건수 순으로 정렬해 연결하고, 무의미한 재시도를 멈추고 명령·경로·제약 조건을 프롬프트에 명시하도록 안내한다.
  - `evalBroadPromptChurn`(`broad-prompt-churn`): 프롬프트당 과도한 도구 호출이 발생한 세션을 연결하고, 대상 파일 지정 및 사전 계획 수립 습관을 제안한다.
- **`internal/usage/insight/rules_tools.go` & `rules_workflow.go`**
  - 모든 클라이언트의 셸 도구를 통합해 `bash-instead-of-tools` 및 `repeated-external-program`을 평가하고, 각 인사이트에 원인 `SessionIDs`를 연결했다.

### 4.5 CLI, 데스크톱 브리지 및 React UI (`cmd/trace-usage`, `desktop`)

- **`cmd/trace-usage/flags.go`, `run.go`, `main.go`**
  - `--client claude|antigravity|codex|auto|all` 플래그를 추가하고 `--root DIR` 지정 시 `provider.Scan`을 통해 포맷을 자동 판별하도록 개선했다.
- **`desktop/usage.go`, `desktop/usage_bridge.go`, `desktop/i18n.go`**
  - 데스크톱 시작 시 3대 클라이언트의 기본 폴더를 등록하고, `Bridge.PickUsageRoot(client)`로 네이티브 폴더 선택 대화상자를 통해 특정 폴더를 추가한다. 비활성화된 폴더를 다시 켤 때는 네이티브 확인 대화상자로 사용자 동의를 거친다.
- **`desktop/frontend/src/usage/**`**
  - `index.tsx`(클라이언트·폴더 필터 툴바), `ClientOverviewCard.tsx`(대시보드 클라이언트별 전달 현황), `SessionTable.tsx`(클라이언트·미전달 배지), `SessionDetail.tsx`(세션 진단 인사이트 카드), `TimelineRow.tsx`(`$ command` 프리뷰 및 응답 전달 배지), `SourcesRootsCard.tsx`(기본/특정 폴더 관리 카드)를 구현하고 한/영 메시지 카탈로그를 완비했다.

---

## 5. 리팩토링이 성공적으로 처리되었음을 검증하는 시나리오

### 시나리오 1: 3대 클라이언트 기본 폴더 + 특정 폴더 통합 수집 및 격리 검증
1. **목적**: Claude Code, Antigravity CLI, Codex 기본 세션 폴더 동시 스캔, 클라이언트별 필터링, 특정 폴더 추가(`AddCustomRoot`) 및 비활성화/제거 시 데이터 정합성을 검증한다.
2. **실행 명령**:
   ```bash
   go test -v -race -count=1 -run TestMultiClientDefaultAndCustomRootsEndToEnd ./internal/usage/service/...
   ```
3. **검증 결과**:
   - 3개 기본 폴더 스캔 후 `Overview.Sessions == 3`, `Overview.Clients` 3개 클라이언트 분리 집계, `ToolPending == 1`, `ToolErrors == 1` 일치 확인.
   - `AddCustomRoot`로 특정 폴더 등록 시 `ClientAuto`가 Codex 롤아웃 포맷을 자동 판별해 `Sessions == 4`로 증가하고, 폴더 비활성화 시 해당 폴더의 세션만 즉시 제외되어 `Sessions == 3`으로 복귀함을 확인.

### 시나리오 2: 셸 명령어 언래핑 및 도구 응답 전달(`Delivery`) 상태 검증
1. **목적**: LLM이 실행한 셸 명령어 추출과 도구 응답 전달 상태(`delivered`, `error`, `pending`, `truncated`, `orphan`)가 페이지 분할과 무관하게 정확히 표시되는지 검증한다.
2. **실행 명령**:
   ```bash
   go test -v -race -count=1 ./internal/usage/provider/... ./internal/usage/timeline/...
   ```
3. **검증 결과**:
   - Codex `/bin/zsh -lc 'rg --files internal'` 호출이 `rg --files internal`로 언래핑됨을 확인.
   - Claude 미응답 도구 호출이 `Delivery == "pending"`으로, Antigravity 비정상 종료 명령이 `Delivery == "error"`로, 출력 절단 응답이 `Delivery == "truncated"`로 정확히 분류되며 `limit = 1..N` 페이지 분할 불변성 테스트(`TestReadPagingMatchesFullRead`)를 통과함을 확인.

### 시나리오 3: 세션 연결형 습관·오류 인사이트 및 다국어(한/영) 규칙 검증
1. **목적**: 16개 인사이트 규칙의 판정 정확도, 원인 `SessionIDs` 연결, 한국어/영어 문장 형식 및 포맷 인자 무결성을 검증한다.
2. **실행 명령**:
   ```bash
   go test -v -race -count=1 ./internal/usage/insight/...
   ```
3. **검증 결과**:
   - `TestDebuggingAndHabitRules`, `TestEveryRuleWritesEveryLocale`, `TestMessageTablesAreComplete`, `TestEvaluateOrdersBySeverityThenRuleThenID` 전 항목 통과.
   - Antigravity `run_command` 실패율 과다 및 `cat`/`grep` 반복 실행 시 대상 세션 ID 목록이 인사이트에 정확히 첨부됨을 확인.

### 시나리오 4: 실제 Antigravity CLI 세션 폴더 대상 CLI 종단 간(Live) 분석 검증
1. **목적**: 실제 로컬 Antigravity CLI 대화 디렉터리를 `--root` 특정 폴더로 지정하여 파싱·집계·인사이트 생성을 실증한다.
2. **실행 명령**:
   ```bash
   go run ./cmd/trace-usage --root ~/.gemini/antigravity-cli/brain/<conversation-id> --days 7 --sessions 3 --pretty
   ```
3. **검증 결과**:
   - `ClientAuto`가 `"client": "antigravity"`를 자동 판별하고 `transcript_full.jsonl`을 스킵 라인 0건(`linesSkipped: 0`)으로 수집.
   - 모델별 토큰·캐시 적중률, 도구별 호출/실패/미전달 건수, 그리고 세션 ID가 연결된 진단 인사이트가 정상 JSON 리포트로 출력됨을 확인.

### 시나리오 5: 프론트엔드 프로덕션 빌드 및 데스크톱 네이티브 브리지 보안 검증
1. **목적**: TypeScript 타입 안정성, Vite 번들 빌드, Wails 브리지의 네이티브 확인 대화상자 게이팅 및 다국어 카탈로그 정합성을 검증한다.
2. **실행 명령**:
   ```bash
   npm --prefix desktop/frontend run build
   go test -C desktop -race -count=1 -run 'Test.*Usage|TestDialog|TestBridge|TestSetLocale|TestPromptLabel|TestIncludePrompt|TestHomeRelative|TestRelease|TestNative' .
   ```
3. **검증 결과**:
   - `tsc --noEmit && vite build` 오류 0건 통과.
   - `TestPickUsageRoot`(폴더 선택·취소·잘못된 클라이언트 거부), `TestUsageConfirmationRouting`(폴더 활성화 확인 창 게이팅), `TestBridgeErrorCodesHaveMessages`, `TestDialogCatalogCoversLocales` 전 항목 통과.

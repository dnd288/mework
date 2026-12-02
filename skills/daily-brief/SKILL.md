---
name: daily-brief
description: Tổng hợp bản tin đầu ngày hoặc báo cáo trạng thái công việc cá nhân từ Mework (Pending Approvals, Active Jobs, Event Stream, Blazo Telemetry) để bạn rà soát nhanh trước khi làm việc.
---

# Personal Daily Brief Skill

## Khi nào sử dụng
- Vào đầu ngày làm việc hoặc cuối ngày khi bạn muốn xem toàn cảnh những gì đang chờ duyệt trên `mework`.
- Khi gọi agent kèm bối cảnh API cục bộ của daemon (`http://127.0.0.1:8080` hoặc cổng cấu hình `HTTP_PORT`).

## Nguồn dữ liệu có thể kiểm tra (Read-only)
- `GET /api/v1/dashboard/state` — Trạng thái hàng chờ duyệt (`approvals` với `title`, `badge`, `subtitle`, `summary`, `status`), jobs đang chạy (`active_jobs`), danh sách pipelines (`pipelines`), trạng thái connectors & plugins đang bật (`ingestors`), và trạng thái observability (`blazo_online`).
- `GET /api/v1/catalog` — Danh mục Core Connectors và Plugins đang kích hoạt trong `core.Registry` (kèm `config_schema` và `commands`).
- `GET /health` — Tình trạng sức khoẻ daemon và version hiện tại.

## Cấu trúc bản tin đầu ngày

Trình bày ngắn gọn, ưu tiên theo mức độ cần quyết định:

1. **Cần bạn quyết định ngay (Pending Approvals)**
   - Liệt kê các thẻ ở trạng thái `PENDING_APPROVAL` theo nhóm `badge` / `pipeline_name`.
   - Ghi rõ `job_id`, `title`, `subtitle` và danh sách hành động khả dụng trong `actions`.
2. **Công việc đang chạy hoặc mới lỗi**
   - Nêu các job trong `active_jobs` hoặc các bản ghi ở trạng thái `FAILED` kèm `error` ngắn.
3. **Tình trạng kết nối & Telemetry**
   - Đọc động từ map `ingestors`: nêu các Core Connectors (`mezon_shadow_bot`, `mezon_bot`, `mezon_cli`, `agent_runner`, `webhook`) và các Plugins đang bật trong môi trường hiện tại, cảnh báo nếu mục nào `online: false` hoặc có `last_error`.

## Guardrails
- Chỉ tổng hợp thông tin thực sự đọc được từ API; không suy đoán dữ liệu không có trong response.
- Không tự ý gọi các endpoint mutate / approval action (`POST /api/v1/approvals/*/actions/*`) trong quá trình lập Daily Brief.

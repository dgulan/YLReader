---
name: ylreader-design-eng
description: >-
  YLReader v2 前端设计工程与微交互规范（基于 Vue 3、原生 CSS 阅读器、Element Plus 管理端与 iOS/Android PWA）。
  用于设计、打磨、重构或评审书架、阅读器、弹窗抽屉、动效曲线、移动端手势与布局稳定性，并强制按 Before / After / Why 结构输出评审结论。
---

# YLReader Design Engineering Skill

本技能为 YLReader v2 的前端 UI 与微交互工程规范，提炼自现代设计工程最佳实践，并与仓库 [AGENTS.md](../../../AGENTS.md) 的双层 UI 架构红线严格对齐。

---

## 1. 架构红线（不可突破）

1. **双层 UI 严格隔离**：
   - **核心阅读器域**（`frontend/src/views/reader/`：`ReaderView.vue`、`SourceSwitcher.vue`、`BookmarksPanel.vue`、`ChapterOverrideDialog.vue`、`ReaderFontPicker.vue`）：禁用 Element Plus 弹窗/布局，禁用任何第三方重型动画库（Framer Motion / GSAP 等）；仅使用**原生 CSS Grid/Flex + CSS Variables + 原生 CSS Transition / `<Transition>` + 轻量 Pointer Events**，确保移动端 PWA 高帧率与 5 套主题一致。
   - **管理与外围视图**（书架、书源管理、账号/会话、系统设置）：基于 Element Plus，统一样式令牌，保持视觉纸面克制感（低饱和墨绿 + 温润纸底）。
2. **安全与离线契约优先于视觉效果**：
   - 动效与过渡不得阻塞或延迟会话失效清理（`pagehide` 同步检查点）、离线草稿保护或 `AbortSignal` 取消边界。
   - 未确认登录状态（`user.state === 'unknown'`）期间绝不挂载受保护路由内容。

---

## 2. 动效决策框架（Animation Decision Framework）

编写任何动效代码前，先按**交互频率**判定是否应该加动效：

| 频次分级 | 典型场景 | 策略 | 时长上限 |
|---|---|---|---|
| **高频操作**（每分钟多次） | 翻页、切章、正文滚屏、目录虚拟列表滚动、搜索输入过滤 | **克制/零装饰动效**；正文翻页与滚动必须零延迟、不黏手 | `0ms`（仅允许进度指示 ≤ `140ms`） |
| **中频触控**（常规交互） | 工具栏按钮、主题色块、分段控件、书架卡片点击、Tab 切换 | **实体微反馈**（如 `:active` 轻压 `scale(0.97)`、背景色/边框轻过渡） | `100–160ms` |
| **低频空间切换**（层级变化） | 阅读器顶/底栏显隐、设置抽屉、原生 `<dialog>` 弹窗（目录/换源/书签/单章覆盖）、Toast、封面淡入 | **可中断空间连续过渡**（明确进出方向与原点） | `160–240ms`（硬上限 `< 300ms`） |

---

## 3. 物理曲线、合成性能与现代 CSS 准则

1. **禁用 `ease-in` 作为 UI 入场曲线**：
   - `ease-in` 与默认 `ease` 在起步阶段偏慢，会让界面显得迟钝。
   - UI 入场、按压与状态切换统一使用 **`ease-out` 自定义曲线**，推荐在 `frontend/src/style.css` 的 `:root` 维护统一令牌：
     ```css
     --ease-out-ui: cubic-bezier(0.23, 1, 0.32, 1);
     --dur-press: 120ms;
     --dur-ui: 160ms;
     --dur-sheet: 220ms;
     ```
2. **只动画 GPU 合成属性（`transform` / `opacity`）**：
   - 严禁对 `width`、`height`、`top`、`left`、`margin`、`padding` 做过渡（例如进度条必须用 `transform: scaleX(...)` + `transform-origin: left`，禁止 `transition: width`）。
   - 禁止 `transition: all ...`，必须显式列出属性名。
3. **禁止 `scale(0)` 入场 & 坚持 Origin-Aware**：
   - 弹窗与气泡入场使用 `scale(0.95–0.97) → scale(1)` 搭配 `opacity: 0 → 1`，避免卡通弹跳感。
   - 下拉菜单与浮层设置与触发锚点一致的 `transform-origin`（如右上角按钮展开的菜单设为 `transform-origin: top right`）。
4. **优先可中断的 CSS Transition，谨慎使用 `@keyframes`**：
   - 高交互组件（抽屉、菜单、Toast）优先 CSS Transition 或 Vue `<Transition>`，确保用户中途取消或再次点击时不会生硬跳帧。
   - 原生 `<dialog>` 支持以 `@starting-style` + `transition-behavior: allow-discrete` 做渐进增强，老旧浏览器自动无损降级为瞬间显隐。
5. **强制尊重 `prefers-reduced-motion`**：
   - 所有非必需位移/缩放/淡入淡出过渡一律包裹在 `@media (prefers-reduced-motion: no-preference) { ... }` 中。

---

## 4. 移动端 iOS / Android PWA 原生手感清单

1. **触控热区**：移动端主要交互按钮（导航、弹窗关闭、书架操作、结果「加入书架 / 重新选源」）目标热区 `≥ 44px`（或在视觉紧凑处用伪元素 `::after` 扩展不可见命中区，避免误触）。
2. **触觉视觉反馈**：移动端 `@media (hover: hover)` 不生效，按钮、分段开关与列表行须提供 `:active:not(:disabled)` 轻缩放或底色反馈，并配合 `touch-action: manipulation` 消除双击延迟。
3. **安全区与视口单位**：全屏与固定底栏统一使用 `100dvh`、`env(safe-area-inset-top/bottom/left/right)`，输入框在移动端保持 `font-size: 16px` 防止 iOS Safari 聚焦缩放。
4. **手势隔离与防穿透**：
   - 滚动容器设置 `overscroll-behavior: contain` 防止 iOS 橡皮筋误触发父级滚动；
   - 若为底部抽屉增加“下拉跟手关闭 + 速度阈值判定”，必须仅在内部滚动容器 `scrollTop === 0` 时接管纵向拖拽，并与 `touchNavigation.ts` 的横向翻页/Tab 切换手势严格互斥（角度与轴向锁定）。

---

## 5. 布局稳定性（CLS）与极端边界压测（Break-UI）

每次修改 UI 后，按以下清单逐项自检：
- **图片与异步内容占位**：封面容器锁定 `aspect-ratio: 3 / 4`，异步图片加载完成后使用 `160ms ease-out` `opacity` 淡入，不引起卡片高度跳变。
- **数字等宽防抖**：章节进度、百分比、搜索计数、延迟毫秒数、书架统计统一使用 `font-variant-numeric: tabular-nums`。
- **文本溢出防护**：Flex/Grid 子项必须设置 `min-width: 0`，长书名/URL/源名使用 `overflow-wrap: anywhere` 或受控省略号。
- **极端压测矩阵**：
  - `320px` / `375px` 极窄屏与横屏小高度（`max-height: 450px`）；
  - 超长无空格中英文书名、作者名、章节名；
  - 5 套阅读主题（日间 / 书卷 / 羊皮纸 / 护眼 / 夜间）对比度与 `theme-color` 状态栏同步；
  - 键盘 `Tab` 焦点环（`:focus-visible`）完整可见。

---

## 6. 强制评审输出格式与验证门禁

对任意组件执行 UI / 动效审计或重构评审时，**必须输出结构化三列表**：

| 位置与现状（Before） | 建议改动（After） | 设计工程理由（Why） |
|---|---|---|
| `path:line` + 当前实现（如 `transition: width .15s linear`） | 目标实现（如 `transform: scaleX(...)` + `150ms var(--ease-out-ui)`） | 性能 / 响应速度 / 触控手感 / 可中断性 / 布局稳定性依据 |

落地代码后必须满足仓库前端门禁：
- `bash scripts/release/ci-v2.sh frontend`（`vue-tsc --noEmit`、`vitest run`、`vite build`）全部通过。

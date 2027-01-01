# YLReader v2 书架与阅读器 UI / 交互设计工程审计清单

> 本清单依据 [.agents/skills/ylreader-design-eng/SKILL.md](../../.agents/skills/ylreader-design-eng/SKILL.md) 对当前 `main` 分支的**阅读器域**（`ReaderView.vue`、`SourceSwitcher.vue`、`BookmarksPanel.vue`、`ChapterOverrideDialog.vue`）与**书架域**（`BookshelfView.vue`、`BookCover.vue`、`style.css`）执行逐项静态审计，严格遵循 `AGENTS.md` 双层 UI 边界（阅读器零重型库、纯原生 CSS）。

---

## 一、核心审计清单（`Before / After / Why`）

### P1 · 高体感收益（优先落地）

| # | 位置与现状（Before） | 建议改动（After） | 设计工程理由（Why） |
|---|---|---|---|
| **UI-01** | `frontend/src/views/reader/ReaderView.vue:1985-1986`<br>`.reader-chapter-track > span { transition: width .15s linear; }` | 进度条子元素固定 `width: 100%; transform-origin: left;`，通过 `transform: scaleX(ratio)` 更新，过渡改为 `transition: transform var(--dur-press, 120ms) var(--ease-out-ui);` | `width` 属于布局属性，滚动/翻页高频更新会触发 Reflow；`scaleX` 走 GPU 合成层且 `ease-out` 起步响应更干脆 |
| **UI-02** | `frontend/src/views/reader/ReaderView.vue:1798-1812, 1966-1975, 2042-2055`<br>`.reader-header`、`.reader-footer`、`.reader-settings` 由 `v-if` 瞬间硬切显隐，无任何过渡 | 使用 Vue `<Transition>` + GPU 合成属性：`header` `translateY(-100%)`、`footer` `translateY(100%)`、`settings` `translateY(16px) + opacity: 0`，时长 `180–220ms var(--ease-out-ui)`，包裹于 `prefers-reduced-motion: no-preference` | 移动端 PWA 轻点唤出/收起工具栏与排版抽屉是最高频的层级切换之一，可中断滑入显著建立空间连续感且不影响正文帧率 |
| **UI-03** | `frontend/src/views/reader/ReaderView.vue:2131-2142`<br>`SourceSwitcher.vue:649-650`<br>`BookmarksPanel.vue:111`<br>`ChapterOverrideDialog.vue:230-240`<br>4 个原生 `<dialog>` 均瞬间闪现，且圆角不统一（`16px` vs `10px`） | 统一 `border-radius: 16px`；用 `@starting-style` + `transition-behavior: allow-discrete` 为 `dialog[open]` 与 `::backdrop` 渐进增强 `opacity: 0; transform: scale(0.96) translateY(6px)` → `opacity: 1; transform: none`（`180ms var(--ease-out-ui)`） | 符合“禁止 `scale(0)`”与渐进增强原则：现代 Safari/Chrome 获得原生弹窗微缩入场，旧浏览器无损降级，且 4 个阅读器弹窗视觉语言统一 |
| **UI-04** | `frontend/src/views/reader/ReaderView.vue:1778-1790, 2117-2128`<br>`SourceSwitcher.vue:655-666`<br>触屏端工具栏按钮、排版分段控件、换源列表行缺少 `:active` 按压反馈 | 在 `@media (prefers-reduced-motion: no-preference)` 下为按钮与可点击列表项补充 `:active:not(:disabled) { transform: scale(0.97); }`（`transition: transform var(--dur-press) var(--ease-out-ui), background-color var(--dur-ui) var(--ease-out-ui)`） | iOS/Android 触屏无 `:hover`，即时微缩放让点击主题、字号步进、切章与选源拥有原生 App 的实体确认感 |
| **UI-05** | `frontend/src/views/bookshelf/BookshelfView.vue:1345-1365`<br>`.shelf-toast { animation: shelf-toast-lifetime 3000ms ease-in-out; }` | 改为入场/离场可中断过渡（`<Transition>`：`opacity: 0; transform: translate(-50%, 8px) scale(0.98)` → `translate(-50%, 0) scale(1)`，`180ms var(--ease-out-ui)`），不再把整个 3 秒生命周期锁死在单条 `ease-in-out` keyframe 中 | `ease-in-out` 起步偏慢；单条 3000ms keyframe 在用户手动关闭或新 Toast 覆盖时不可中断，容易产生闪烁 |

---

### P2 · 视觉细节与移动端触控一致性

| # | 位置与现状（Before） | 建议改动（After） | 设计工程理由（Why） |
|---|---|---|---|
| **UI-06** | `frontend/src/style.css:1, 149-151`<br>仅顶栏硬编码 `160ms cubic-bezier(0.22, 1, 0.36, 1)`，各视图各自散落 `ease` / `linear` / `ease-in-out` | 在 `:root` 统一定义 `--ease-out-ui: cubic-bezier(0.23, 1, 0.32, 1)`、`--dur-press: 120ms`、`--dur-ui: 160ms`、`--dur-sheet: 220ms`，全局复用同一套动效令牌 | 消除不同页面的“速度分裂感”，降低后续样式维护成本 |
| **UI-07** | `frontend/src/views/bookshelf/BookshelfView.vue:1214, 1309-1311`<br>`.book-menu-items`（卡片更多菜单）瞬间弹出，无锚点原点过渡 | 根据菜单展开方向设置 `transform-origin: top right`（最左列 `top left`），以 `scale(0.95) + opacity` 在 `150ms var(--ease-out-ui)` 内展开 | Origin-aware 弹出明确建立“按钮 → 菜单”的视觉因果关系，避免菜单凭空闪现 |
| **UI-08** | `frontend/src/views/bookshelf/BookCover.vue:163-164`<br>`.book-cover-img.pending { opacity: 0; }`（就绪时瞬间变为 `1`）与 `.book-open` 无桌面悬浮/移动按压反馈 | 为 `.book-cover-img` 增加 `transition: opacity 160ms var(--ease-out-ui)`；为 `.book-open` 增加桌面 `@media (hover: hover)` 轻微上浮（`translateY(-2px)`）与触屏 `:active` 微压（`scale(0.98)`） | 封面异步解码完成时柔和显现，避免书架成片封面突兀闪烁；同时保持 `aspect-ratio: 3 / 4` 零 CLS |
| **UI-09** | `frontend/src/views/bookshelf/BookshelfView.vue:1244`<br>`.el-tabs__item` 使用 `transition: ... 140ms ease` 且未包裹 `prefers-reduced-motion` | 迁入 `@media (prefers-reduced-motion: no-preference)` 并改用 `150ms var(--ease-out-ui)` | 去除默认 `ease` 的起步迟滞，确保系统开启“减弱动态效果”时全站零遗漏 |
| **UI-10** | `frontend/src/views/bookshelf/BookshelfView.vue:1299, 1315`<br>`BookmarksPanel.vue:111`<br>`ChapterOverrideDialog.vue:248`<br>移动端书架排序/筛选按钮与发现页「加入书架」高度仅 `28px`；书签与单章覆盖弹窗移动端按钮未统一 `44px` 最小热区 | 移动端（`@media (max-width: 650px), (pointer: coarse)`）统一将弹窗操作按钮提升至 `min-height: 44px`，紧凑型 `28px` 胶囊按钮通过扩大外边距或 `::after` 扩展不可见命中区至 ≥ `38–44px` | 对齐 Apple HIG 移动端触控标准，显著降低单手拇指操作误触率 |

---

### P3 · 进阶移动端原生体验（按需分期）

| # | 位置与现状（Before） | 建议改动（After） | 设计工程理由（Why） |
|---|---|---|---|
| **UI-11** | `frontend/src/views/reader/ReaderView.vue:2042-2065`<br>`.reader-settings` 底部设置抽屉仅支持点「关闭」或点正文关闭，无下拉手柄与下拉跟手关闭手势 | 顶部增加低干扰视觉手柄条（`36px × 4px` 胶囊），仅在 `.reader-settings-scroll.scrollTop === 0` 时监听纵向 Pointer 拖拽跟手位移（`translateY`）与速度阈值关闭，与 `touchNavigation.ts` 横向翻页手势严格互斥 | 贴近 iOS 原生 Bottom Sheet（Vaul）体验，单手阅读调完字号/主题后顺手一划即收起 |
| **UI-12** | 缺乏移动端极端视口与超长文本的回归清单 | 基于 `ylreader-design-eng` 第 5 节，在后续 UI 改动时固定核查：`320px` 极窄屏、横屏 `450px` 高度、50 字无空格书名、5 套主题对比度及键盘 `:focus-visible` | 防止微交互改版引入新的溢出、遮挡或可访问性回归 |

---

## 二、建议分期实施路线

1. **第一期（纯 CSS + Vue `<Transition>`，零手势状态机变更，风险最低）**：落地 **UI-01 ~ UI-10**，覆盖全部动效令牌、GPU 进度条、阅读器工具栏/弹窗顺滑显隐、按压微反馈、封面柔和淡入、Toast 可中断过渡与移动端热区补齐。
2. **第二期（轻量 Pointer Events，需配套 Vitest 手势单测）**：落地 **UI-11**（设置抽屉下拉跟手关闭，保证与 `touchNavigation.ts` 和 iOS 滚屏零冲突）。

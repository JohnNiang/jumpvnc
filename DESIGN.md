---
name: JumpVNC 青绿原生
description: 桌面客户端的连接管理、远程会话与原生窗口共用的视觉规范
colors:
  primary: "#117863"
  on-primary: "#FFFFFF"
  text: "#233132"
  secondary: "#59676A"
  surface: "#FFFFFF"
  sidebar: "#F1F4F4"
  titlebar: "#ECF0F0"
  divider: "#DCE3E2"
  selected: "#E5F0EE"
  danger: "#B23D38"
typography:
  title:
    fontSize: "15px"
    fontWeight: 600
    lineHeight: 1.45
  body:
    fontSize: "13px"
    fontWeight: 400
    lineHeight: 1.45
  action:
    fontSize: "13px"
    fontWeight: 500
    lineHeight: 1.45
  caption:
    fontSize: "12px"
    fontWeight: 400
    lineHeight: 1.45
rounded:
  control: "6px"
  popover: "12px"
spacing:
  tight: "4px"
  gap: "8px"
  group: "12px"
  inset: "16px"
components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    typography: "{typography.action}"
    rounded: "{rounded.control}"
    height: "30px"
  button-secondary:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text}"
    typography: "{typography.action}"
    rounded: "{rounded.control}"
    height: "30px"
  field:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    height: "30px"
  list-row:
    typography: "{typography.body}"
    height: "36px"
  icon:
    size: "16px"
  panel:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text}"
    rounded: "{rounded.popover}"
    padding: "{spacing.inset}"
---

# JumpVNC 客户端设计规范

## Overview

采用方案 A「青绿原生」。远程桌面是工作区，客户端控件保持紧凑、清晰、克制。连接管理、会话工具、文件传输、锁屏操作和原生标题栏使用同一套视觉规则。远端画面和系统绘制的窗口按钮保留原貌。

文件头定义浅色界面的基准值。新增界面直接采用，已有界面随相关功能修改逐步对齐。规范不改变现有操作入口、权限或功能行为。

## Colors

- 用 `surface` 承载内容和浮层，`sidebar` 区分导航、轻量分组和悬停行，`titlebar` 用于窗口顶栏。相邻区域用 1px 的 `divider` 或留白分隔。
- 正文用 `text`。路径、大小、时间等次要信息用 `secondary`。图标跟随文字颜色。
- 同一操作组最多突出一个主操作。主按钮用 `primary` 底和 `on-primary` 文字。选中行用 `selected` 底和 `primary` 文字，配合勾选、字重或位置标明状态。
- `danger` 用于错误和破坏性操作。错误写明发生了什么和可执行的下一步，保留文字或图标提示。普通取消、关闭和返回使用中性色。

## Typography

沿用系统字体，Web 字体栈为 `-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif`。原生控件使用系统等效字重和逻辑尺寸。

| 用途 | 文字角色 |
| --- | --- |
| 同级面板、侧栏和对话框标题 | `title` |
| 表单标签、菜单项、正文、输入值和错误提示 | `body` |
| 操作按钮、工具栏、标签页 | `action` |
| 表头、时间、进度数值和简短辅助信息 | `caption` |

数字变化频繁的百分比、速率和文件大小用等宽数字。同一行的数值与单位保持同字号。功能文字最小 12px，空间不足时先调整布局。

## Layout

控件内部紧密元素用 `tight`，图文和相邻控件用 `gap`，独立操作组用 `group`，面板左右留白用 `inset`。列表单行按 `list-row` 的高度排布，双行连接名称和地址按内容增高。表单标签左对齐，同组输入控件右边缘对齐。

窄窗口优先隐藏次要列、折行或将次要操作收进菜单。图标按钮保留可访问名称和悬停提示。长文件名可截断并提供查看全名的方式，扩展名和操作按钮应始终可见。

## Elevation & Depth

固定顶栏、侧栏和列表平铺。浮动菜单、对话框与锁屏操作条使用不透明面板，统一阴影为 `0 12px 32px #07152330, 0 2px 6px #07152320`。浮层应避开窗口边界、滚动容器和远端登录输入区域。

## Shapes

按钮、输入框、选择框和选中行用 `control` 圆角。浮层外框用 `popover` 圆角。开关和进度轨道按自身高度取圆端。优先复用已有的线性图标，基准网格为 24 × 24，描边 1.75，端点和转角取圆。

## Components

- **按钮与输入框**　同一行等高。关闭按钮使用与标准按钮等高的正方形点击区。次按钮使用细边框，工具栏和行内次操作平时无底色，悬停时显示浅灰底。
- **状态**　键盘焦点用 2px 青绿轮廓，外偏移 1px。按下时加深底色，禁用时降低强调并禁止触发。加载期间保持控件宽度稳定，避免重复提交。
- **面板**　文件、设置、剪贴板等同级面板共用标题和关闭按钮位置。标题左对齐，关闭按钮靠右，分组之间用间距或细分隔线。菜单短标签直接写动作。
- **传输与提示**　文件名、取消或重试动作同排。进度条高 4px，数值与状态在下方对齐。局部错误贴近对应操作，保留重试入口。
- **锁屏**　沿用与工具菜单一致的底色、字号、图标和阴影。操作条位于远程画面内，检查缩放和黑边，避免遮住密码框。

## Do's and Don'ts

改动 [连接管理](client/frontend/manager.css)、[远程会话](client/frontend/style.css) 或 [原生顶栏](client/workspace.go) 时，检查其他入口是否已有同类控件。沿用共享的角色和组件，避免同名操作在不同窗口出现不同的主色、字重或按钮尺寸。

交付前按改动范围验收。

- 对照连接管理、会话工具、文件传输、锁屏解锁中涉及的场景，保留实际界面截图。
- 检查常用窗口和窄窗口、中英文长文案，以及相关的悬停、键盘焦点、选中、禁用、加载和错误状态。
- 检查弹出菜单没有被裁切，关闭和取消始终可达，远程画面缩放不改变本地控件大小。

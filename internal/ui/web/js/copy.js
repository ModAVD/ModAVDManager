// Every text of the page, in one place: the other modules take their words from T and write none themselves. (The dialogs
// that have not been rebuilt yet still carry their own; a text moves here when its dialog is rebuilt.)
//
// How the texts are written: docs/ui-text.md. A text with a changing part is a function. The Chinese is the key of the
// translation (internal/i18n), so every one goes through t() with a plain string, and a parameter is never called t.
// Constants here are translated when this module is evaluated, after i18n.js has read the locale.

import { t } from './i18n.js';
import * as i18n from './i18n.js';

export const T = {

  unit: {
    sets: (n) => t('{n} 台', { n }),
  },

  time: {
    sec: (n) => t('剩余约 {n} 秒', { n }),
    min: (n) => t('剩余约 {n} 分钟', { n }),
    needSec: (n) => t('约需 {n} 秒', { n }),
    needMin: (n) => t('约需 {n} 分钟', { n }),
  },

  // buttons used in several places
  act: {
    boot: t('开机'),
    stop: t('关机'),
    reboot: t('重新开机'),
    cancel: t('取消'),
    cancelBoot: t('取消开机'),
    cancelNew: t('取消新建'),
    view: t('查看画面'),
    resume: t('继续新建'),
    mend: t('恢复并开机'),
    unbridge: t('停用并开机'),
    del: t('删除'),
    folder: t('打开文件夹'),
    log: t('导出日志'),
    getComp: t('下载组件'),
    how: t('查看帮助'),
    why: t('查看原因'),
    retry: t('重试'),
    relink: t('重新连接'),
    more: t('更多操作'),
    force: t('强制关机'),
  },

  // the state of an instance
  st: {
    on: t('运行中'),
    off: t('已关机'),
    boot: t('正在开机'),
    stop: t('正在关机'),
    create: t('正在新建'),
    createN: t('新建未完成'),
    fail: t('开机失败'),
    old: t('版本过旧'),
    bridge: t('执行桥更新失败'),
    busy: t('正在处理'),
    loading: t('正在加载画面'),
    loadBad: t('画面加载失败'),
  },

  // the same word names an entry and the page it opens
  page: {
    comp: t('组件'),
    feed: t('问题反馈'),
    set: t('设置'),
    create: t('新建实例'),
    import: t('导入游戏'),
    keymap: t('按键映射'),
    proxy: t('应用代理'),
    clone: t('复制实例'),
  },

  top: {
    update: t('可更新'),
    newer: (version) => t('有新版本 ModAVD {version}', { version }),
    look: t('外观'),
    sys: t('跟随系统'),
    light: t('浅色'),
    dark: t('深色'),
    window: t('窗口控制'),
    min: t('最小化'),
    max: t('最大化'),
    restore: t('还原'),
    close: t('关闭'),
    home: t('在浏览器中打开项目主页'),
    inst: t('实例'),
    view: t('显示方式'),
    cards: t('卡片'),
    list: t('列表'),
    arrange: t('排列窗口'),
    delMany: t('批量删除'),
    full: t('实例已达上限（9 台）'),
  },

  // what keeps every instance of an engine from starting (bootgate.js)
  gate: {
    any: t('暂时无法开机，请在「组件」中查看原因'),
    get: t('缺少必需组件，请先下载'),
    image: t('缺少安卓 14 系统镜像，此镜像已不再提供下载'),
    engine: t('模拟器文件不完整，请重新安装或更新 ModAVD'),
    engineT: t('模拟器文件不完整'),
    engineX: t('请重新安装或更新 ModAVD，仅下载组件无法解决此问题'),
  },

  // 更多操作 of a card: the entries that are no page and no button, and why one cannot be used now
  menu: {
    bridgeOff: t('停用执行桥'),
    bridgeBack: t('恢复执行桥'),
    forceHint: t('仅在实例无响应时使用'),
    forceWhy: t('强制关机会立即结束实例，可能丢失最近几秒的数据'),
    play: t('启动游戏'),
    apk: t('安装 APK…'),
    shopIn: t('安装 Play 商店'),
    shopOut: t('卸载 Play 商店'),
    gsf: t('复制设备编号（GSF ID）'),
    ksuOn: t('启用 KernelSU'),
    ksuOff: t('停用 KernelSU'),
    mods: t('安装 KernelSU 模块'),
    rootOn: t('允许应用申请 root 权限'),
    rootOff: t('收回 root 权限'),
    rootApp: t('检查 KernelSU 应用'),
    gles32: t('OpenGL ES 更改为 3.2'),
    gles31: t('OpenGL ES 恢复为 3.1'),
    glesHint: t('仅更改向应用声明的版本'),
    free: t('释放空间'),
    freeWhy: t('回收实例中已删除文件占用的空间。实例运行时会先关机，完成后自动重新开机。'),
    logs: t('查看日志'),
    adb: t('复制 ADB 地址'),
    proxyLater: t('需要启用 KernelSU，更改在下次开机时生效'),
    off: t('关机后可用'),
    on: t('开机后可用'),
    wait: t('开机或关机完成后可用'),
    mended: t('恢复执行桥后可用'),
    bridge: t('需要启用执行桥'),
    ksu: t('需要启用 KernelSU'),
  },

  card: {
    cfg: (cpu, mem, fps) => t('{cpu} 核 · {mem} GB · {fps} 帧', { cpu, mem, fps }),
    disk: (size) => t('已占用 {size}', { size }),
    limit: (gb) => t('存储容量上限 {gb} GB', { gb }),
    proxy: t('正在使用应用代理'),
    proxyOf: (state) => t('应用代理：{state}', { state }),
    a14: t('安卓 14'),
    engine: t('无法识别此实例的系统版本'),
    ksu: t('KernelSU 已启用'),
    bare: t('正在后台运行，未打开窗口'),
    adb: (address) => t('复制 ADB 地址 {address}，供脚本和工具连接', { address }),
    bootOf: (name) => t('将「{name}」开机', { name }),
    viewOf: (name) => t('查看「{name}」的画面', { name }),
    moreOf: (name) => t('「{name}」的更多操作', { name }),
    named: (name, ...states) => [i18n.quote(name), ...states.filter(Boolean)].join(i18n.comma()),
    viewOff: t('开机后即可查看画面'),
    first: t('首次开机需要初始化，约需 1 至 2 分钟'),
    old: t('此实例来自早期预览版，当前版本已不支持，数据也无法迁移。请新建实例继续使用；删除前可以打开文件夹备份原文件。'),
    cant: t('当前版本不支持此操作'),
    half: t('新建在首次开机时中断。可以继续新建，或删除此实例。'),
    halfDo: t('可以继续新建，或删除此实例'),
    log: (path) => t('日志：{path}', { path }),
    unknown: t('原因未知'),
    diag: t('诊断模式'),
    soft: t('无法使用显卡加速，游戏可能卡顿。请更新显卡驱动，然后重启此实例。'),
    softSet: t('此实例设置为不使用显卡加速，游戏可能卡顿'),
  },

  // no instance yet, or the list cannot be read
  empty: {
    none: t('新建第一台实例'),
    what: t('每台实例相当于一部独立的安卓手机，可以分别安装应用和游戏'),
    bad: t('无法读取实例'),
    badNote: t('ModAVD 后台程序未响应，请重试'),
  },

  // the steps under a progress bar
  step: {
    boot1: t('启动模拟器'),
    boot2: t('启动安卓系统'),
    boot3: t('完成系统设置'),
    wait: t('等待新建'),
    new1: t('准备存储空间'),
    new2: t('首次开机'),
    new3: t('初始化系统'),
    new4: t('完成并关机'),
    prep: t('准备导入'),
    copy: t('复制游戏数据'),
    install: t('安装应用'),
    trim: t('回收空间'),
    pack: t('压缩存储文件'),
    last: t('最后处理'),
  },

  // what is being done to an instance, while it is being done
  doing: {
    'import-game': t('正在导入游戏'),
    install: t('正在安装 APK'),
    clone: t('正在复制实例'),
    'disk-compact': t('正在释放空间'),
    'disk-reclaim': t('正在释放空间'),
    'app-root': t('正在更改应用 root 权限'),
    'playstore-install': t('正在安装 Play 商店'),
    'playstore-uninstall': t('正在卸载 Play 商店'),
    'ksu-install': t('正在启用 KernelSU'),
    'ksu-uninstall': t('正在停用 KernelSU'),
    'ksu-module-install': t('正在安装模块'),
    'ksu-module-remove': t('正在卸载模块'),
    'bridge-restore': t('正在恢复执行桥'),
    bridgeOff: t('正在停用执行桥'), // the same task on an instance of the new engine
    log: t('正在导出日志'),
    logOther: t('正在导出其他日志，请完成后重试'),
    'gles32-on': t('正在更改 OpenGL ES 版本'),
    'gles32-off': t('正在更改 OpenGL ES 版本'),
  },

  // the interface colour
  pal: {
    title: t('颜色'),
    more: t('更多颜色'),
    coral: t('珊瑚'),
    amber: t('琥珀'),
    pine: t('松绿'),
    lake: t('湖水'),
    sea: t('海蓝'),
    wist: t('紫藤'),
    sakura: t('樱粉'),
    graphite: t('石墨'),
    own: t('自定义'),
    vivid: (n) => t('鲜艳，第 {n} 种', { n }),
    soft: (n) => t('柔和，第 {n} 种', { n }),
    plain: (n) => t('素雅，第 {n} 种', { n }),
    code: t('颜色代码'),
    pick: t('从屏幕取色'),
  },

  // the line over the desk while the back end does not answer (until the status line takes it over)
  link: {
    ing: t('正在重新连接'),
    stale: t('ModAVD 后台程序未响应，当前显示的是断开前的画面和状态'),
    lost: t('连接已断开。请关闭窗口并重新打开 ModAVD。'),
  },
};

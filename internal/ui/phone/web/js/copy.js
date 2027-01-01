// Every text of the phone page, in Chinese and in English, side by side. The page takes them from T and has no words
// elsewhere. It picks the language itself, by the phone's own: the computer may be set to another one, and a phone that
// is not paired yet cannot ask it.
//
// How the Chinese is written: docs/ui-text.md. scripts/test_phone_copy.mjs checks that, and that both have the same keys.

const zh = {
  time: {
    sec: (n) => `剩余约 ${n} 秒`,
    min: (n) => `剩余约 ${n} 分钟`,
  },

  // buttons
  act: {
    boot: '开机',
    stop: '关机',
    reboot: '重新开机',
    cancel: '取消',
    view: '查看画面',
    more: '更多',
    back: '返回',
    home: '主页',
    recents: '最近任务',
    exit: '返回列表',
    turn: '旋转屏幕',
    shot: '截图',
    full: '全屏',
    fullOff: '退出全屏',
    keyboard: '键盘',
    relink: '重新连接',
    take: '切换到本机',
    got: '知道了',
    done: '完成',
    layout: '布局',
    auto: '自动排列',
  },

  size: { title: '卡片大小', S: '小', M: '中', L: '大' },
  quality: { title: '画质', auto: '自动', low: '流畅', std: '标准', high: '清晰' },

  // what an instance is doing
  st: {
    on: '运行中',
    off: '已关机',
    boot: '正在开机',
    grace: '3 秒后关机',
    stop: '正在关机',
    create: '正在新建',
    fail: '开机失败',
    half: '新建未完成',
    blocked: '无法开机',
  },
  // what the buttons of a card say instead when nothing can be done from the phone
  note: {
    half: '请在电脑上继续新建',
    blocked: '请在电脑上处理',
  },
  step: {
    boot1: '启动模拟器',
    boot2: '启动安卓系统',
    boot3: '完成系统设置',
    new1: '准备存储空间',
    new2: '首次开机',
    new3: '初始化系统',
    new4: '完成并关机',
  },

  // read aloud only: the three pages, and what has no words on it
  aria: {
    home: '全部实例',
    control: '操作实例',
    pair: '配对',
    tools: '展开工具栏',
    keyboardOff: '收起键盘',
    enter: '回车',
    code: '6 位配对码',
    view: (name) => `查看「${name}」的画面`,
    boot: (name) => `将「${name}」开机`,
    of: (name, state, note = '') => `「${name}」，${state}${note && `，${note}`}`,
  },

  pair: {
    title: '输入配对码',
    where: '在电脑上打开「手机访问」即可查看',
    wrong: (n) => `配对码不正确，还可以尝试 ${n} 次`,
    over: '尝试次数过多，请输入电脑上显示的新配对码',
    expired: '配对码已失效，请输入电脑上显示的新配对码',
    closed: '请先在电脑上打开「手机访问」，再输入配对码',
    often: '操作过于频繁，请稍后重试',
    full: '已配对的手机已达上限，请先在电脑上移除不使用的手机',
    gone: '此手机的配对已失效，请重新配对',
    refused: '连接请求已被拒绝',
    stale: '二维码已失效，请重新扫描，或输入配对码',
    // not in the computer's network
    scan: '请扫描电脑上的二维码',
    check: '请在电脑上确认',
    checkNote: '请核对电脑上的数字，与此处相同时，在电脑上选择「允许查看」',
    late: '连接已过期，请重新扫描电脑上的二维码',
    denied: '电脑已拒绝连接，请重新扫描电脑上的二维码',
    old: '二维码已失效，请重新扫描电脑上的二维码',
  },

  link: {
    ok: '已连接',
    view: '已连接（仅查看）',
    again: '正在重新连接',
    lost: '无法连接到电脑',
    blind: '无法显示画面',
    blindNote: '请在电脑上查看原因',
    lostNote: '请确认电脑已开机并开启「手机访问」，且手机与电脑连接同一网络',
    taken: '其他设备正在操作此实例',
    full: '同时查看画面的手机已达上限',
    fullNote: '请先在其他手机上返回列表',
  },

  home: {
    none: '暂无实例，请在电脑上新建',
    failed: '操作失败，请在电脑上查看原因',
  },

  control: {
    viewOnly: '此手机仅可查看',
    viewOnlyNote: '要操作实例，请在电脑的「手机访问」中将权限改为「可操作」',
    viewOnlyFar: '以当前方式连接时，无法操作实例',
    shot: '截图已保存到此手机',
    input: '输入文字',
    noField: '请先在画面中点击要输入文字的位置',
    staleScreen: '画面已变化，请在新画面上重试',
    waitingRotation: '正在确认屏幕方向，请稍后再试',
    oldScreen: '请刷新页面后再操作',
    window: '这台实例的输入法还是旧版，电脑上打开窗口时无法从手机输入文字。重启实例后可以输入。',
    ime: '此实例当前的输入法不支持从手机输入文字',
    unsent: '刚输入的内容可能未发送，请查看画面后再继续',
    delay: (n) => `延迟 ${n} 毫秒`,
    fps: (n) => `${n} 帧`,
  },

  guide: {
    title: '添加到主屏幕后全屏使用',
    share: '点击\n「共享」',
    add: '选择\n「添加到主屏幕」',
    open: '从主屏幕\n打开',
  },
};

const en = {
  time: {
    sec: (n) => `About ${n} s left`,
    min: (n) => `About ${n} min left`,
  },

  act: {
    boot: 'Start',
    stop: 'Shut down',
    reboot: 'Start again',
    cancel: 'Cancel',
    view: 'View',
    more: 'More',
    back: 'Back',
    home: 'Home',
    recents: 'Recents',
    exit: 'List',
    turn: 'Rotate',
    shot: 'Screenshot',
    full: 'Full screen',
    fullOff: 'Exit full',
    keyboard: 'Keyboard',
    relink: 'Reconnect',
    take: 'Use this phone',
    got: 'Got it',
    done: 'Done',
    layout: 'Layout',
    auto: 'Arrange',
  },

  size: { title: 'Card size', S: 'S', M: 'M', L: 'L' },
  quality: { title: 'Picture quality', auto: 'Auto', low: 'Smooth', std: 'Standard', high: 'Sharp' },

  st: {
    on: 'Running',
    off: 'Shut down',
    boot: 'Starting',
    grace: 'Shutting down in 3 s',
    stop: 'Shutting down',
    create: 'Creating',
    fail: 'Start failed',
    half: 'Setup unfinished',
    blocked: 'Cannot start',
  },
  note: {
    half: 'Finish on the computer',
    blocked: 'Fix it on the computer',
  },
  step: {
    boot1: 'Launching the emulator',
    boot2: 'Booting Android',
    boot3: 'Finishing the setup',
    new1: 'Preparing storage',
    new2: 'First start',
    new3: 'Setting up the system',
    new4: 'Finishing',
  },

  aria: {
    home: 'All instances',
    control: 'Control an instance',
    pair: 'Pairing',
    tools: 'Show the toolbar',
    keyboardOff: 'Hide the keyboard',
    enter: 'Enter',
    code: '6-digit pairing code',
    view: (name) => `View the screen of “${name}”`,
    boot: (name) => `Start “${name}”`,
    of: (name, state, note = '') => `“${name}”, ${state}${note && `, ${note}`}`,
  },

  pair: {
    title: 'Enter the pairing code',
    where: 'Open Phone access on the computer to see it',
    wrong: (n) => `Wrong code. ${n} ${n === 1 ? 'try' : 'tries'} left`,
    over: 'Too many tries. Enter the new code shown on the computer',
    expired: 'This code has expired. Enter the new one shown on the computer',
    closed: 'Open Phone access on the computer first, then enter the code',
    often: 'Too many requests. Try again later',
    full: 'Too many phones are paired. Remove one on the computer first',
    gone: 'This phone is no longer paired. Pair it again',
    refused: 'The request was declined',
    stale: 'This QR code has expired. Scan it again, or enter the code',
    scan: 'Scan the QR code on the computer',
    check: 'Confirm on the computer',
    checkNote: 'Compare the number on the computer. If it is the same as here, choose Allow viewing there',
    late: 'The request has expired. Scan the QR code on the computer again',
    denied: 'The request was declined. To connect, scan the QR code on the computer again',
    old: 'This QR code has expired. Scan the one on the computer again',
  },

  link: {
    ok: 'Connected',
    view: 'Connected (view only)',
    again: 'Reconnecting',
    lost: 'Cannot reach the computer',
    blind: 'Cannot show the picture',
    blindNote: 'See why on the computer',
    lostNote: 'Check that the computer is on, Phone access is enabled, and the phone is on the same network as the computer',
    taken: 'Another device is using this instance',
    full: 'Too many phones are viewing at once',
    fullNote: 'Go back to the list on another phone first',
  },

  home: {
    none: 'No instances. Create one on the computer',
    failed: 'That did not work. See why on the computer',
  },

  control: {
    viewOnly: 'This phone can only view',
    viewOnlyNote: 'To control the instance, change the permission of this phone to Control in Phone access on the computer',
    viewOnlyFar: 'Connected this way, a phone cannot control instances',
    shot: 'Screenshot saved to this phone',
    input: 'Enter text',
    noField: 'First tap the place in the picture to type in',
    staleScreen: 'The picture has changed. Try again on the new picture.',
    waitingRotation: 'Checking the screen orientation. Try again in a moment.',
    oldScreen: 'Reload the page to control this instance.',
    window: 'This instance still has an older input method, which takes no text from a phone while its window is open. Restart the instance to type from here',
    ime: 'The keyboard used in this instance does not take text from the phone',
    unsent: 'The last text may not have arrived. Check the picture before you go on',
    delay: (n) => `${n} ms delay`,
    fps: (n) => `${n} fps`,
  },

  guide: {
    title: 'Full screen from the Home Screen',
    share: 'Tap\nShare',
    add: 'Choose Add to\nHome Screen',
    open: 'Open it from\nthe Home Screen',
  },
};

export const TEXTS = { zh, en };

// languageOf: 'zh' for a phone set to any Chinese, 'en' for every other language
export const languageOf = (tags) => (/^zh\b/i.test([tags].flat()[0] || '') ? 'zh' : 'en');

export const language = languageOf(globalThis.navigator?.languages?.length ? navigator.languages : globalThis.navigator?.language);
export const T = TEXTS[language];

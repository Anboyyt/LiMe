// 语言选项与海报语言偏好的展示/解析（媒体库弹窗与系统设置共用）

export const METADATA_LANGUAGES = [
  ['zh-CN', '简体中文'],
  ['zh-TW', '繁體中文（台灣）'],
  ['zh-HK', '繁體中文（香港）'],
  ['en-US', 'English'],
  ['ja-JP', '日本語'],
  ['ko-KR', '한국어'],
  ['fr-FR', 'Français'],
  ['de-DE', 'Deutsch'],
  ['es-ES', 'Español'],
  ['it-IT', 'Italiano'],
  ['ru-RU', 'Русский'],
  ['pt-BR', 'Português'],
  ['th-TH', 'ไทย'],
  ['ar-SA', 'العربية'],
  ['hi-IN', 'हिन्दी'],
  ['id-ID', 'Bahasa Indonesia'],
  ['tr-TR', 'Türkçe'],
  ['pl-PL', 'Polski'],
  ['nl-NL', 'Nederlands'],
  ['sv-SE', 'Svenska'],
  ['vi-VN', 'Tiếng Việt'],
];

export const POSTER_LANGUAGES = [
  ['zh', '中文'],
  ['en', '英文'],
  ['ja', '日文'],
  ['ko', '韩文'],
  ['fr', '法文'],
  ['de', '德文'],
  ['es', '西班牙文'],
  ['it', '意大利文'],
  ['ru', '俄文'],
  ['pt', '葡萄牙文'],
  ['th', '泰文'],
  ['hi', '印地语'],
  ['ar', '阿拉伯文'],
  ['id', '印尼文'],
  ['tr', '土耳其文'],
  ['pl', '波兰文'],
  ['nl', '荷兰文'],
  ['sv', '瑞典文'],
  ['vi', '越南文'],
];

export function metadataLangLabel(code) {
  if (!code) return '';
  const key = String(code).toLowerCase();
  const hit = METADATA_LANGUAGES.find(([v]) => v.toLowerCase() === key);
  return hit ? hit[1] : code;
}

export function posterLangLabel(code) {
  const key = String(code || '').toLowerCase().split(/[-_]/)[0];
  if (key === 'cn') return '中文';
  const hit = POSTER_LANGUAGES.find(([v]) => v === key);
  return hit ? hit[1] : key;
}

// posterModeOf 把偏好值归为三种模式：original / textless / codes（指定语言）。
export function posterModeOf(pref) {
  const v = String(pref || '').trim().toLowerCase();
  if (v === 'original' || v === 'textless') return v;
  return 'codes';
}

export function posterCodesOf(pref) {
  return String(pref || '')
    .trim()
    .toLowerCase()
    .split(',')
    .map((s) => s.split(/[-_]/)[0])
    .filter(Boolean);
}

// posterPrefLabel 把偏好值转成面板上的可读文案，例如「原语言」「中文 → 英文优先」。
export function posterPrefLabel(pref) {
  const mode = posterModeOf(pref);
  if (mode === 'original') return '原语言';
  if (mode === 'textless') return '无字优先';
  const codes = posterCodesOf(pref);
  if (!codes.length) return '中文优先';
  return codes.map(posterLangLabel).join(' → ') + '优先';
}

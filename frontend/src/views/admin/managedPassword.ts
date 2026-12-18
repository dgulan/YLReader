const encoder = new TextEncoder()

export function passwordChecks(value: string) {
  return {
    length: [...value].length >= 8,
    upper: /[A-Z]/.test(value),
    lower: /[a-z]/.test(value),
    digit: /[0-9]/.test(value),
    supported: encoder.encode(value).length <= 256 &&
      !/[\u0000\r\n]/u.test(value) && !/[\uD800-\uDFFF]/u.test(value),
  }
}

export function validManagedPassword(value: string) {
  return Object.values(passwordChecks(value)).every(Boolean)
}

export const passwordRules = [
  ['length', '至少 8 个字符'],
  ['upper', '包含英文字母大写（A–Z）'],
  ['lower', '包含英文字母小写（a–z）'],
  ['digit', '包含数字（0–9）'],
  ['supported', '不超过 256 UTF-8 字节，不含换行或 NUL'],
] as const

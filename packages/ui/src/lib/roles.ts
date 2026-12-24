import { tr } from '../i18n';

const BUILTIN: Record<string, string> = { '所有者': tr('所有者'), '管理员': tr('管理员'), '成员': tr('成员'), '数据查看者': tr('数据查看者') }; // i18n-ignore
/** 组织角色的显示名：内置角色在数据库里是中文名，按界面语言显示；自定义角色原样显示 */
export const roleText = (name?: string) => BUILTIN[name ?? ''] ?? name ?? '';

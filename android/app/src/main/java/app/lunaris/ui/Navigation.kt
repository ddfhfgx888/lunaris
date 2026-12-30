package app.lunaris.ui

/** 应用内的页面。侧栏的功能入口与设置页（含各分类子页）都由它路由。 */
enum class Dest {
    Chat, CodeHub, Settings, SettingsGeneral, SettingsAccount, SettingsPrivacy, SettingsBilling, SettingsFeatures,
    Usage, Projects, ProjectNew, ProjectDetail, Assistants, Artifacts, Tasks, Connectors, Skills, Memories, Plugins, Reflect, Downloads, Gallery, ChangePassword, Store, SetPassword, Security, Invite, Devices, SkillMarket, McpMarket, Personalization, PersonaMarket, Organizations, OrgDetail, TeamHome, TeamChats, TeamKnowledge, Import,
}

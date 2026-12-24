package app.lunaris.ui.chat

import app.lunaris.i18n.tr
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Mono
import app.lunaris.ui.theme.Space

/** Code 会话的 Git 面板：状态、差异、提交、推送；第一次需要保存 Git 凭据（建议使用权限最小的访问令牌）。 */
@Composable
fun GitSheet(vm: ChatViewModel, onDismiss: () -> Unit) {
    val c = LunarisTheme.colors
    val st by vm.state.collectAsState()
    var message by remember { mutableStateOf("") }
    var branch by remember { mutableStateOf("") }
    var user by remember { mutableStateOf("") }
    var token by remember { mutableStateOf("") }
    var name by remember { mutableStateOf("") }
    var email by remember { mutableStateOf("") }
    var editing by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) { vm.loadGit() }
    LaunchedEffect(st.gitCfg) { st.gitCfg?.let { user = it.username; name = it.name; email = it.email } }
    val configured = st.gitCfg?.configured == true

    LunarisSheet(onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = Space.s4), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
            Text("Git", style = MaterialTheme.typography.titleMedium, color = c.text)
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                Pill(tr("状态"), { vm.runGit("status") })
                Pill(tr("差异"), { vm.runGit("diff") })
            }
            SectionLabel(tr("提交"))
            Field(message, { message = it }, tr("提交说明"), Modifier.fillMaxWidth())
            PrimaryButton(tr("提交全部改动"), { vm.runGit("commit", message = message.trim()); message = "" }, Modifier.fillMaxWidth(), enabled = message.isNotBlank() && configured, loading = st.gitBusy)
            SectionLabel(tr("推送"))
            Field(branch, { branch = it }, tr("目标分支（留空推到同名分支）"), Modifier.fillMaxWidth())
            PrimaryButton(tr("推送到 origin"), { vm.runGit("push", branch = branch.trim().ifBlank { null }) }, Modifier.fillMaxWidth(), enabled = configured, loading = st.gitBusy)
            if (!configured || editing) {
                SectionLabel(tr("Git 凭据"))
                Text(tr("提交和推送需要先保存凭据。令牌加密保存在服务器上，只在推送时使用。"), style = MaterialTheme.typography.bodySmall, color = c.text3)
                Field(user, { user = it }, tr("用户名"), Modifier.fillMaxWidth())
                Field(token, { token = it }, if (configured) tr("令牌（留空沿用已保存的）") else tr("访问令牌"), Modifier.fillMaxWidth(), password = true)
                Field(name, { name = it }, tr("提交者名称"), Modifier.fillMaxWidth())
                Field(email, { email = it }, tr("提交者邮箱"), Modifier.fillMaxWidth())
                PrimaryButton(
                    tr("保存凭据"), { vm.saveGit(user.trim(), token.ifBlank { null }, name.trim(), email.trim()); token = ""; editing = false },
                    Modifier.fillMaxWidth(), enabled = user.isNotBlank() && name.isNotBlank() && email.contains("@") && (configured || token.isNotBlank()),
                )
            } else {
                Pill(tr("修改凭据"), { editing = true })
            }
            st.gitOutput?.let { out ->
                SectionLabel(tr("输出"))
                SelectionContainer {
                    Text(
                        out.ifBlank { tr("（没有输出）") }, fontFamily = Mono, style = MaterialTheme.typography.bodySmall, color = c.text,
                        modifier = Modifier.fillMaxWidth().heightIn(max = 280.dp).clip(RoundedCornerShape(14.dp)).background(c.subtle)
                            .verticalScroll(rememberScrollState()).horizontalScroll(rememberScrollState()).padding(Space.s3),
                    )
                }
            }
        }
    }
}

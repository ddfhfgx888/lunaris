package app.lunaris.ui.components

import app.lunaris.i18n.tr
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.lunaris.data.SavedAccount
import app.lunaris.ui.chat.LunarisSheet
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space

/** 切换账号面板（参照 Claude App）：已保存的账号（当前的打勾）、添加账号。 */
@Composable
fun AccountSwitcherSheet(
    accounts: List<SavedAccount>,
    activeEmail: String?,
    onSwitch: (SavedAccount) -> Unit,
    onAdd: () -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LunarisTheme.colors
    LunarisSheet(onDismiss) {
        Text(tr("切换账号"), Modifier.padding(horizontal = Space.s6, vertical = Space.s2), style = MaterialTheme.typography.titleMedium, color = c.text2)
        Column(Modifier.heightIn(max = 420.dp).verticalScroll(rememberScrollState())) {
            accounts.forEach { a ->
                val active = a.email == activeEmail
                Row(
                    Modifier.fillMaxWidth().clickable(enabled = !active) { onSwitch(a); onDismiss() }.padding(horizontal = Space.s6, vertical = Space.s3),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(Space.s3),
                ) {
                    Box(Modifier.size(40.dp).clip(CircleShape).background(c.accent), contentAlignment = Alignment.Center) {
                        Text((a.name?.takeIf { it.isNotBlank() } ?: a.email).firstOrNull()?.uppercase() ?: "?", color = c.onAccent, style = MaterialTheme.typography.titleMedium)
                    }
                    Column(Modifier.weight(1f)) {
                        Text(a.name?.takeIf { it.isNotBlank() } ?: a.email.substringBefore('@'), color = c.text, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(a.email, color = c.text3, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    if (active) Icon(Icons.Outlined.Check, tr("当前账号"), tint = c.accent)
                }
            }
        }
        Row(
            Modifier.fillMaxWidth().clickable { onAdd(); onDismiss() }.padding(horizontal = Space.s6, vertical = Space.s3),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Space.s3),
        ) {
            Box(Modifier.size(40.dp).clip(CircleShape).background(c.subtle), contentAlignment = Alignment.Center) { Icon(Icons.Outlined.Add, null, tint = c.text) }
            Text(tr("添加账号"), color = c.text, style = MaterialTheme.typography.titleMedium)
        }
    }
}

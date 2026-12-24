package app.lunaris.ui.components

import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.unit.dp
import app.lunaris.i18n.tr
import app.lunaris.ui.theme.LunarisTheme

/** 等待用户确认的一次删除：说明删的是什么，以及确认后做什么。 */
class PendingDelete(val message: String, val confirm: String = tr("删除"), val run: () -> Unit)

/** 删除不可恢复的内容前的确认框；[pending] 为空时不显示。 */
@Composable
fun ConfirmDelete(pending: PendingDelete?, onClose: () -> Unit) {
    if (pending == null) return
    val c = LunarisTheme.colors
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text(pending.confirm) },
        text = { Text(pending.message) },
        confirmButton = { TextButton({ onClose(); pending.run() }) { Text(pending.confirm, color = c.danger) } },
        dismissButton = { TextButton(onClose) { Text(tr("取消"), color = c.text) } },
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}

package app.lunaris

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import app.lunaris.ui.AppViewModel
import app.lunaris.ui.LunarisRoot
import org.koin.androidx.viewmodel.ext.android.viewModel

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        handleDeepLink(intent)
        setContent { LunarisRoot() }
    }

    override fun onNewIntent(intent: android.content.Intent) {
        super.onNewIntent(intent)
        handleDeepLink(intent)
    }

    /** Google 登录：系统浏览器授权后经 lunaris://oauth/callback?code=… 回到 App，交给 AppViewModel 用 PKCE 换令牌。 */
    private fun handleDeepLink(intent: android.content.Intent?) {
        val uri = intent?.data ?: return
        val vm: AppViewModel by viewModel()
        if (uri.scheme == "lunaris" && uri.host == "oauth") {
            vm.googleCallback(uri.getQueryParameter("code"), uri.getQueryParameter("error"))
        } else if (uri.scheme == "https" || uri.scheme == "http") {
            val segs = uri.pathSegments
            val code = if (segs.size >= 2 && segs[0] == "invite") segs[1] else uri.getQueryParameter("ref")
            vm.setInviteCode(code)
        } else return
        intent.data = null
    }
}

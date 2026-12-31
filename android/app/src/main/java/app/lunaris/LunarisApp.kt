package app.lunaris

import android.app.Application
import app.lunaris.data.SettingsStore
import app.lunaris.net.ApiClient
import app.lunaris.net.LunarisApi
import app.lunaris.ui.AppViewModel
import app.lunaris.ui.chat.ChatViewModel
import app.lunaris.ui.screens.AccountViewModel
import app.lunaris.ui.screens.LibraryViewModel
import app.lunaris.ui.screens.TasksViewModel
import org.koin.android.ext.koin.androidContext
import org.koin.core.context.startKoin
import org.koin.core.module.dsl.viewModel
import org.koin.dsl.module

val appModule = module {
    single { SettingsStore(androidContext()) }
    single { ApiClient(get()) }
    single { LunarisApi(get()) }
    single { app.lunaris.data.UpdateManager(androidContext(), get()) }
    viewModel { AppViewModel(get(), get(), get()) }
    viewModel { ChatViewModel(get(), get()) }
    viewModel { AccountViewModel(get()) }
    viewModel { LibraryViewModel(get()) }
    viewModel { TasksViewModel(get()) }
    viewModel { app.lunaris.ui.screens.ProjectViewModel(get()) }
}

class LunarisApp : Application() {
    override fun onCreate() {
        super.onCreate()
        app.lunaris.i18n.I18n.init(this)
        runCatching {
            app.lunaris.net.ClientInfo.version = packageManager.getPackageInfo(packageName, 0).versionName ?: "0"
            val sp = getSharedPreferences("lunaris_install", MODE_PRIVATE)
            val id = sp.getString("id", null) ?: java.util.UUID.randomUUID().toString().also { sp.edit().putString("id", it).apply() }
            app.lunaris.net.ClientInfo.deviceId = id
        }
        startKoin {
            androidContext(this@LunarisApp)
            modules(appModule)
        }
    }

    override fun onConfigurationChanged(newConfig: android.content.res.Configuration) {
        super.onConfigurationChanged(newConfig)
        app.lunaris.i18n.I18n.onSystemConfigChanged(newConfig)
    }
}

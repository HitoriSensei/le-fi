package io.github.hitorisensei.lefi

import android.app.NotificationManager
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.viewModels
import androidx.core.content.IntentCompat
import io.github.hitorisensei.lefi.go.mobile.Mobile
import io.github.hitorisensei.lefi.ui.HomeState
import io.github.hitorisensei.lefi.ui.LeFiApp
import kotlinx.coroutines.flow.MutableStateFlow

/** Something another app shared with us, waiting for the screen to take it. */
sealed interface Shared {
    data class Files(val uris: List<Uri>) : Shared
    data class Channel(val name: String) : Shared
}

class MainActivity : ComponentActivity() {
    private val home by viewModels<HomeState>()
    private val shared = MutableStateFlow<Shared?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        AppSettings.load(this)
        if (savedInstanceState == null) takeShared(intent)
        setContent { LeFiApp(home, shared) }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        takeShared(intent)
    }

    override fun onStop() {
        super.onStop()
        Transfers.visible = false
    }

    override fun onStart() {
        super.onStart()
        Transfers.visible = true
        getSystemService(NotificationManager::class.java).cancel(TransferService.RESULT_NOTIFICATION)
    }

    private fun takeShared(intent: Intent) {
        val uris = when (intent.action) {
            Intent.ACTION_SEND ->
                listOfNotNull(IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java))
            Intent.ACTION_SEND_MULTIPLE ->
                IntentCompat.getParcelableArrayListExtra(intent, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
            else -> return
        }
        val channel = Mobile.parseChannel(intent.getStringExtra(Intent.EXTRA_TEXT).orEmpty())
        if (uris.isNotEmpty()) shared.value = Shared.Files(uris)
        else if (channel.isNotEmpty()) shared.value = Shared.Channel(channel)
    }
}

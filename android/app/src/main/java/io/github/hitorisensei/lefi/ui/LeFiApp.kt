package io.github.hitorisensei.lefi.ui

import android.Manifest
import android.app.Application
import android.net.Uri
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.RequestPermission
import androidx.annotation.StringRes
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import io.github.hitorisensei.lefi.PickedFiles
import io.github.hitorisensei.lefi.R
import io.github.hitorisensei.lefi.Request
import io.github.hitorisensei.lefi.Shared
import io.github.hitorisensei.lefi.TransferState
import io.github.hitorisensei.lefi.Transfers
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

enum class Tab { SEND, RECEIVE }

class HomeState(application: Application) : AndroidViewModel(application) {
    var tab by mutableStateOf(Tab.SEND)
    var files by mutableStateOf<PickedFiles?>(null)
    var reading by mutableStateOf(false)
        private set
    @get:StringRes
    var pickError by mutableStateOf<Int?>(null)
        private set
    var channelInput by mutableStateOf("")
    var scanning by mutableStateOf(false)
    var scannedForSend by mutableStateOf<String?>(null)

    fun pick(uris: List<Uri>) {
        if (uris.isEmpty()) return
        read(R.string.failed_other) { PickedFiles.fromUris(getApplication(), uris) }
    }

    fun pickFolder(tree: Uri) = read(R.string.folder_failed) {
        PickedFiles.fromTree(getApplication(), tree)
    }

    private fun read(@StringRes error: Int, block: () -> PickedFiles?) {
        reading = true
        pickError = null
        viewModelScope.launch {
            val picked = withContext(Dispatchers.IO) { runCatching(block) }
            reading = false
            val result = picked.getOrNull()
            when {
                result == null -> pickError = error
                result.entries.isEmpty() -> pickError = R.string.folder_empty
                else -> files = result
            }
        }
    }
}

@Composable
fun LeFiApp(model: HomeState, shared: MutableStateFlow<Shared?>) = LeFiTheme {
    val context = LocalContext.current
    val state by Transfers.state.collectAsStateWithLifecycle()
    val incoming by shared.collectAsStateWithLifecycle()

    LaunchedEffect(incoming) {
        when (val it = incoming) {
            is Shared.Files -> {
                model.tab = Tab.SEND
                model.files = null
                model.pick(it.uris)
            }
            is Shared.Channel -> {
                model.tab = Tab.RECEIVE
                model.channelInput = it.name
            }
            null -> return@LaunchedEffect
        }
        shared.value = null
        Transfers.dismiss()
    }

    val askNotifications = rememberLauncherForActivityResult(RequestPermission()) {}
    val start = { request: Request ->
        // The transfer runs without it too, there's just no notification.
        if (Build.VERSION.SDK_INT >= 33) askNotifications.launch(Manifest.permission.POST_NOTIFICATIONS)
        Transfers.start(context, request)
    }

    // Once sent or received, the next transfer starts from scratch.
    LaunchedEffect(state is TransferState.Done) {
        if (state is TransferState.Done) {
            model.files = null
            model.channelInput = ""
        }
    }

    Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
        val current = state
        if (model.scanning && current is TransferState.Idle) {
            ScanScreen(
                onScanned = { channel ->
                    model.scanning = false
                    if (model.tab == Tab.RECEIVE) start(Request.Receive(channel, "")) else model.scannedForSend = channel
                },
                onClose = { model.scanning = false },
            )
            return@Surface
        }
        Box(Modifier.safeDrawingPadding().padding(20.dp), Alignment.TopCenter) {
            Box(Modifier.widthIn(max = 520.dp)) {
                if (current is TransferState.WithRequest) TransferScreen(current) else HomeScreen(model, start)
            }
        }
    }
}

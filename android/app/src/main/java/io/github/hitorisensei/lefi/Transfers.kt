package io.github.hitorisensei.lefi

import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.os.Build
import android.provider.Settings
import android.util.Log
import io.github.hitorisensei.lefi.go.mobile.Listener
import io.github.hitorisensei.lefi.go.mobile.Mobile
import io.github.hitorisensei.lefi.go.mobile.Transfer
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

/** Without a channel we create a link, with one we connect to the other side's. */
sealed interface Request {
    val channel: String?
    val password: String

    data class Send(val files: PickedFiles, override val channel: String?, override val password: String) : Request
    data class Receive(override val channel: String?, override val password: String) : Request

    fun withPassword(password: String): Request = when (this) {
        is Send -> copy(password = password)
        is Receive -> copy(password = password)
    }
}

enum class Failure { PASSWORD_NEEDED, PASSWORD_WRONG, WRONG_DIRECTION, NOT_FOUND, CHECKSUM, TIMEOUT, OTHER }

sealed interface TransferState {
    data object Idle : TransferState

    data class Running(
        override val request: Request,
        val link: String? = null,
        val channel: String? = null,
        /** The tunnel is up, but Cloudflare hasn't added its address to DNS yet. */
        val publishing: Boolean = false,
        /** Null until the first bytes move. */
        val bytes: Long? = null,
        /** Null when unknown. */
        val total: Long? = null,
        val interrupted: Boolean = false,
    ) : TransferState, WithRequest

    data class Done(override val request: Request, val bytes: Long, val file: ReceivedFile?) : TransferState, WithRequest

    data class Failed(override val request: Request, val failure: Failure, val details: String) : TransferState, WithRequest

    sealed interface WithRequest {
        val request: Request
    }
}

/** The one transfer that can run at a time. It outlives the activity, [TransferService] keeps it going. */
object Transfers {
    private val mutableState = MutableStateFlow<TransferState>(TransferState.Idle)
    val state = mutableState.asStateFlow()

    /** Whether the screen is visible, so the result doesn't need a notification. */
    var visible = false

    private var pending: Request? = null
    private var current: Transfer? = null

    fun start(context: Context, request: Request) {
        if (state.value is TransferState.Running) return
        pending = request
        mutableState.value = TransferState.Running(request)
        val intent = Intent(context, TransferService::class.java)
        if (request is Request.Send) {
            // Access to the picked files ends with the activity, unless we
            // pass it on to the service.
            val uris = request.files.grants
            intent.clipData = ClipData.newRawUri(null, uris.first()).apply {
                uris.drop(1).forEach { addItem(ClipData.Item(it)) }
            }
            intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        try {
            context.startForegroundService(intent)
        } catch (e: SecurityException) {
            // Some apps don't let us pass the access on. The transfer still
            // works for as long as the activity is there.
            context.startForegroundService(Intent(context, TransferService::class.java))
        }
    }

    /** Called by the service once it's in the foreground. Returns false when there's nothing to run. */
    fun runPending(context: Context, onClosed: () -> Unit): Boolean {
        val request = pending ?: return false
        pending = null
        Mobile.setTempDir(context.cacheDir.path)
        Mobile.setDNS(AndroidDns)
        val password = request.password
        val channel = request.channel
        current = when (request) {
            is Request.Send -> {
                val files = request.files
                val listener = StateListener(request, null, onClosed)
                if (channel == null) {
                    Mobile.send(files.name, files.archive, files, password, listener)
                } else {
                    Mobile.sendTo(channel, password, files.name, files.archive, files, listener)
                }
            }
            is Request.Receive -> {
                val sink = DownloadsSink(context)
                val listener = StateListener(request, sink, onClosed)
                if (channel == null) {
                    Mobile.receive(deviceName(context), password, sink, listener)
                } else {
                    Mobile.receiveFrom(channel, password, sink, listener)
                }
            }
        }
        return true
    }

    fun cancel() {
        pending = null // the service could be still starting
        if (state.value is TransferState.Running) mutableState.value = TransferState.Idle
        current?.cancel()
    }

    fun timeout() {
        (state.value as? TransferState.Running)?.let {
            mutableState.value = TransferState.Failed(it.request, Failure.TIMEOUT, "")
        }
        current?.cancel()
    }

    /** Goes back to the start after a finished transfer. */
    fun dismiss() {
        if (state.value !is TransferState.Running) mutableState.value = TransferState.Idle
    }

    private fun deviceName(context: Context): String =
        Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME) ?: Build.MODEL

    private class StateListener(
        private val request: Request,
        private val sink: DownloadsSink?,
        private val closed: () -> Unit,
    ) : Listener {
        /** Changes the state only while it's still about this transfer. */
        private fun update(change: (TransferState.Running) -> TransferState) {
            while (true) {
                val old = mutableState.value
                if (old !is TransferState.Running || old.request !== request) return
                if (mutableState.compareAndSet(old, change(old))) return
            }
        }

        override fun onPublishing() = update { it.copy(publishing = true) }

        override fun onReady(channel: String, url: String) = update { it.copy(channel = channel, link = url) }

        override fun onProgress(bytes: Long, total: Long) =
            update { it.copy(bytes = bytes, total = total.takeIf { t -> t >= 0 }, interrupted = false) }

        override fun onWaiting() = update { it.copy(bytes = null, total = null, interrupted = true) }

        override fun onDone(bytes: Long) {
            val file = runCatching { sink?.finish() }.getOrNull()
            update { TransferState.Done(request, bytes, file) }
        }

        override fun onFailed(kind: String, message: String) {
            try {
                sink?.discard()
            } catch (e: Exception) {
                // The file stays hidden and Android deletes it later.
                Log.w("le-fi", "can't delete the unfinished file, leaving it", e)
            }
            val failure = when (kind) {
                Mobile.FailedPassword -> Failure.PASSWORD_NEEDED
                Mobile.FailedWrongPassword -> Failure.PASSWORD_WRONG
                Mobile.FailedWrongDirection -> Failure.WRONG_DIRECTION
                Mobile.FailedNotFound -> Failure.NOT_FOUND
                Mobile.FailedChecksum -> Failure.CHECKSUM
                else -> Failure.OTHER
            }
            update { TransferState.Failed(request, failure, message) }
        }

        override fun onClosed() = closed()
    }
}

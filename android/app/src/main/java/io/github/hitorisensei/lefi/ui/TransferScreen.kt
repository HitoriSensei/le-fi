package io.github.hitorisensei.lefi.ui

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.text.format.Formatter
import android.widget.Toast
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.hitorisensei.lefi.Failure
import io.github.hitorisensei.lefi.R
import io.github.hitorisensei.lefi.ReceivedFile
import io.github.hitorisensei.lefi.Request
import io.github.hitorisensei.lefi.TransferState
import io.github.hitorisensei.lefi.Transfers
import io.github.hitorisensei.lefi.formatProgress

@Composable
fun TransferScreen(state: TransferState.WithRequest) {
    Column(Modifier.fillMaxWidth(), Arrangement.spacedBy(12.dp)) {
        when (state) {
            is TransferState.Running -> Running(state)
            is TransferState.Done -> Done(state)
            is TransferState.Failed -> Failed(state)
        }
    }
}

@Composable
private fun ColumnScope.Running(state: TransferState.Running) {
    val context = LocalContext.current
    val sending = state.request is Request.Send
    val link = state.link
    val bytes = state.bytes
    val total = state.total
    when {
        bytes != null -> {
            val known = total != null && total > 0
            Zone(Modifier.weight(1f), if (known) Frame.Progress(bytes.toFloat() / total) else Frame.Busy) {
                Text(stringResource(if (sending) R.string.sending else R.string.receiving), style = MaterialTheme.typography.titleLarge)
                if (known) Text("${bytes * 100 / total}%", style = MaterialTheme.typography.displayLarge)
                Muted(formatProgress(context, bytes, total))
            }
        }
        link == null -> Zone(Modifier.weight(1f), Frame.Busy) {
            Text(
                stringResource(if (state.request.channel == null) R.string.creating_link else R.string.connecting),
                style = MaterialTheme.typography.titleLarge,
            )
            if (state.publishing) Muted(stringResource(R.string.publishing))
        }
        else -> {
            KeepScreenOn()
            Zone(Modifier.weight(1f)) {
                QrCode(
                    link,
                    stringResource(R.string.qr_description, link),
                    Modifier.weight(1f, fill = false).widthIn(max = 320.dp),
                )
                Text(state.channel.orEmpty(), style = MaterialTheme.typography.titleLarge, textAlign = TextAlign.Center)
                Muted(
                    stringResource(
                        when {
                            state.interrupted -> R.string.retry_waiting
                            sending -> R.string.open_to_download
                            else -> R.string.open_to_upload
                        },
                    ),
                )
            }
            MainButton(stringResource(R.string.share_link)) { share(context, link) }
            SecondButton(stringResource(R.string.copy_link)) { copy(context, link) }
        }
    }
    Centered { PlainButton(stringResource(R.string.cancel)) { Transfers.cancel() } }
}

@Composable
private fun ColumnScope.Done(state: TransferState.Done) {
    val context = LocalContext.current
    val size = Formatter.formatShortFileSize(context, state.bytes)
    Zone(Modifier.weight(1f), Frame.Progress(1f)) {
        ZoneIcon(R.drawable.ic_done)
        Text(
            stringResource(if (state.request is Request.Send) R.string.sent else R.string.received),
            style = MaterialTheme.typography.headlineSmall,
        )
        val name = state.file?.name ?: (state.request as? Request.Send)?.files?.name
        if (name != null) Text(name, textAlign = TextAlign.Center)
        Muted(size)
    }
    state.file?.let { file -> MainButton(stringResource(R.string.open)) { open(context, file) } }
    SecondButton(stringResource(R.string.close)) { Transfers.dismiss() }
}

@Composable
private fun ColumnScope.Failed(state: TransferState.Failed) {
    val context = LocalContext.current
    val needsPassword = state.failure == Failure.PASSWORD_NEEDED || state.failure == Failure.PASSWORD_WRONG
    Zone(Modifier.weight(1f)) {
        if (needsPassword) return@Zone
        ZoneIcon(R.drawable.ic_failed, MaterialTheme.colorScheme.error)
        Text(stringResource(R.string.failed), style = MaterialTheme.typography.headlineSmall)
        val sending = state.request is Request.Send
        Text(
            stringResource(
                when (state.failure) {
                    Failure.WRONG_DIRECTION -> if (sending) R.string.failed_send_to_sender else R.string.failed_receive_from_receiver
                    Failure.NOT_FOUND -> R.string.failed_not_found
                    Failure.CHECKSUM -> R.string.failed_checksum
                    Failure.TIMEOUT -> R.string.failed_timeout
                    else -> R.string.failed_other
                },
            ),
            textAlign = TextAlign.Center,
        )
        if (state.failure == Failure.OTHER) SelectionContainer { Muted(state.details.take(300)) }
    }
    SecondButton(stringResource(R.string.close)) { Transfers.dismiss() }

    if (needsPassword) {
        PasswordDialog(
            stringResource(if (state.failure == Failure.PASSWORD_WRONG) R.string.password_wrong else R.string.password_needed),
            stringResource(R.string.ok),
            optional = false,
            onDismiss = { Transfers.dismiss() },
        ) { Transfers.start(context, state.request.withPassword(it)) }
    }
}

@Composable
private fun Muted(text: String) =
    Text(text, color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.Center)

@Composable
private fun KeepScreenOn() {
    val view = LocalView.current
    DisposableEffect(view) {
        view.keepScreenOn = true
        onDispose { view.keepScreenOn = false }
    }
}

private fun share(context: Context, link: String) {
    val intent = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, link)
    context.startActivity(Intent.createChooser(intent, null))
}

private fun copy(context: Context, link: String) {
    context.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("le-fi", link))
}

private fun open(context: Context, file: ReceivedFile) {
    val intent = Intent(Intent.ACTION_VIEW)
        .setDataAndType(file.uri, file.mimeType)
        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    try {
        context.startActivity(intent)
    } catch (e: ActivityNotFoundException) {
        Toast.makeText(context, R.string.open_failed, Toast.LENGTH_SHORT).show()
    }
}

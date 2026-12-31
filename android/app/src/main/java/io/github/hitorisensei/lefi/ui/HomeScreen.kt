package io.github.hitorisensei.lefi.ui

import android.text.format.Formatter
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.OpenDocumentTree
import androidx.activity.result.contract.ActivityResultContracts.OpenMultipleDocuments
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.PlainTooltip
import androidx.compose.material3.rememberTooltipState
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TooltipAnchorPosition
import androidx.compose.material3.TooltipBox
import androidx.compose.material3.TooltipDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.hitorisensei.lefi.PickedFiles
import io.github.hitorisensei.lefi.R
import io.github.hitorisensei.lefi.Request
import io.github.hitorisensei.lefi.AppSettings
import io.github.hitorisensei.lefi.go.mobile.Mobile
import kotlinx.coroutines.launch

@Composable
fun HomeScreen(model: HomeState, onStart: (Request) -> Unit) {
    Column(Modifier.fillMaxWidth(), Arrangement.spacedBy(12.dp)) {
        when (model.tab) {
            Tab.SEND -> SendTab(model, onStart)
            Tab.RECEIVE -> ReceiveTab(model, onStart)
        }
        SingleChoiceSegmentedButtonRow(Modifier.fillMaxWidth()) {
            Tab.entries.forEachIndexed { i, tab ->
                SegmentedButton(
                    selected = model.tab == tab,
                    onClick = { model.tab = tab },
                    shape = SegmentedButtonDefaults.itemShape(i, Tab.entries.size),
                    modifier = Modifier.heightIn(min = 52.dp),
                    colors = SegmentedButtonDefaults.colors(
                        activeContainerColor = MaterialTheme.colorScheme.surfaceContainerHighest,
                        activeContentColor = MaterialTheme.colorScheme.onSurface,
                        activeBorderColor = MaterialTheme.colorScheme.outlineVariant,
                        inactiveBorderColor = MaterialTheme.colorScheme.outlineVariant,
                        inactiveContainerColor = MaterialTheme.colorScheme.surface,
                        inactiveContentColor = MaterialTheme.colorScheme.onSurfaceVariant,
                    ),
                    icon = {},
                ) { Text(stringResource(if (tab == Tab.SEND) R.string.send else R.string.receive)) }
            }
        }
        DirectSwitch()
        ServerButton()
    }
}

@Composable
private fun DirectSwitch() {
    val context = LocalContext.current
    Row(
        Modifier
            .fillMaxWidth()
            .toggleable(AppSettings.allowDirect, role = Role.Switch) { AppSettings.saveAllowDirect(context, it) }
            .padding(horizontal = 4.dp),
        Arrangement.spacedBy(16.dp),
        Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(stringResource(R.string.allow_direct), Modifier.weight(1f, fill = false))
                DirectInfo()
            }
            if (!AppSettings.allowDirect) {
                Text(
                    stringResource(R.string.allow_direct_off),
                    Modifier.padding(bottom = 8.dp),
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    style = MaterialTheme.typography.bodySmall,
                )
            }
        }
        Switch(AppSettings.allowDirect, onCheckedChange = null)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DirectInfo() {
    // Persistent, as otherwise it's gone before it can be read.
    val state = rememberTooltipState(isPersistent = true)
    val scope = rememberCoroutineScope()
    TooltipBox(
        TooltipDefaults.rememberTooltipPositionProvider(TooltipAnchorPosition.Above),
        tooltip = { PlainTooltip { Text(stringResource(R.string.allow_direct_info)) } },
        state = state,
    ) {
        IconButton({ scope.launch { state.show() } }) {
            Icon(
                painterResource(R.drawable.ic_info),
                stringResource(R.string.more_information),
                Modifier.size(20.dp),
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

@Composable
private fun ServerButton() {
    val context = LocalContext.current
    var ask by rememberSaveable { mutableStateOf(false) }
    Centered {
        TextButton(
            { ask = true },
            Modifier.heightIn(min = 48.dp),
            colors = ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.onSurfaceVariant),
        ) { Text(stringResource(R.string.server, AppSettings.server), maxLines = 1, overflow = TextOverflow.Ellipsis) }
    }
    if (!ask) return

    var input by rememberSaveable { mutableStateOf(AppSettings.server) }
    var invalid by rememberSaveable { mutableStateOf(false) }
    val save = { if (AppSettings.saveServer(context, input)) ask = false else invalid = true }
    AlertDialog(
        onDismissRequest = { ask = false },
        title = { Text(stringResource(R.string.server_title)) },
        text = {
            OutlinedTextField(
                input,
                { input = it; invalid = false },
                Modifier.fillMaxWidth(),
                label = { Text(stringResource(R.string.server_label)) },
                supportingText = {
                    Text(
                        if (invalid) stringResource(R.string.server_invalid)
                        else stringResource(R.string.server_hint, Mobile.DefaultServer),
                    )
                },
                isError = invalid,
                singleLine = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions { save() },
                shape = RoundedCornerShape(16.dp),
            )
        },
        confirmButton = { Button(save) { Text(stringResource(R.string.save)) } },
        dismissButton = { PlainButton(stringResource(R.string.cancel), onClick = { ask = false }) },
    )
}

@Composable
private fun ColumnScope.SendTab(model: HomeState, onStart: (Request) -> Unit) {
    val pickFiles = rememberLauncherForActivityResult(OpenMultipleDocuments()) { model.pick(it) }
    val pickFolder = rememberLauncherForActivityResult(OpenDocumentTree()) { if (it != null) model.pickFolder(it) }
    val files = model.files

    if (files == null) {
        Zone(
            Modifier.weight(1f),
            frame = if (model.reading) Frame.Busy else Frame.Plain,
            onClick = { pickFiles.launch(arrayOf("*/*")) }.takeUnless { model.reading },
        ) {
            ZoneIcon(R.drawable.ic_send)
            Text(
                stringResource(if (model.reading) R.string.reading_folder else R.string.choose_files),
                style = MaterialTheme.typography.headlineSmall,
            )
            val error = model.pickError
            Text(
                stringResource(error ?: R.string.choose_files_hint),
                color = if (error == null) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error,
                textAlign = TextAlign.Center,
            )
        }
        SecondButton(stringResource(R.string.choose_folder), enabled = !model.reading) { pickFolder.launch(null) }
        return
    }

    val password = rememberTextFieldState()
    var askChannel by rememberSaveable { mutableStateOf(false) }
    Zone(Modifier.weight(1f)) {
        ZoneIcon(R.drawable.ic_send)
        FileSummary(files)
        PlainButton(stringResource(R.string.remove)) { model.files = null }
    }
    PasswordField(password, stringResource(R.string.password_optional))
    MainButton(stringResource(R.string.create_link)) { onStart(Request.Send(files, null, password.text.toString())) }
    SecondButton(stringResource(R.string.send_to_channel)) { askChannel = true }

    if (askChannel || model.scannedForSend != null) {
        ChannelDialog(
            initial = model.scannedForSend.orEmpty(),
            onScan = { askChannel = false; model.scanning = true },
            onDismiss = { askChannel = false; model.scannedForSend = null },
        ) {
            askChannel = false
            model.scannedForSend = null
            onStart(Request.Send(files, it, password.text.toString()))
        }
    }
}

@Composable
private fun FileSummary(files: PickedFiles) {
    Text(
        files.name,
        style = MaterialTheme.typography.titleLarge,
        textAlign = TextAlign.Center,
        maxLines = 3,
        overflow = TextOverflow.MiddleEllipsis,
    )
    val size = files.totalSize?.let { Formatter.formatShortFileSize(LocalContext.current, it) }
    val count = if (files.archive) pluralStringResource(R.plurals.file_count, files.fileCount, files.fileCount) else null
    Text(listOfNotNull(count, size).joinToString(", "), color = MaterialTheme.colorScheme.onSurfaceVariant)
}

@Composable
private fun ColumnScope.ReceiveTab(model: HomeState, onStart: (Request) -> Unit) {
    var askPassword by rememberSaveable { mutableStateOf(false) }
    Zone(Modifier.weight(1f), onClick = { model.scanning = true }) {
        ZoneIcon(R.drawable.ic_scan)
        Text(stringResource(R.string.scan_qr), style = MaterialTheme.typography.headlineSmall)
    }
    val channel = Mobile.parseChannel(model.channelInput)
    val connect = { if (channel.isNotEmpty()) onStart(Request.Receive(channel, "")) }
    ChannelField(model.channelInput, { model.channelInput = it }, onDone = connect)
    MainButton(stringResource(R.string.receive), enabled = channel.isNotEmpty(), onClick = connect)
    SecondButton(stringResource(R.string.receive_with_link)) { askPassword = true }

    if (askPassword) {
        PasswordDialog(
            stringResource(R.string.receive_with_link),
            stringResource(R.string.ok),
            optional = true,
            onDismiss = { askPassword = false },
        ) {
            askPassword = false
            onStart(Request.Receive(null, it))
        }
    }
}

@Composable
private fun ChannelField(value: String, onChange: (String) -> Unit, onDone: () -> Unit, onScan: (() -> Unit)? = null) {
    OutlinedTextField(
        value,
        onChange,
        Modifier.fillMaxWidth(),
        label = { Text(stringResource(R.string.channel)) },
        singleLine = true,
        trailingIcon = onScan?.let {
            { IconButton(it) { Icon(painterResource(R.drawable.ic_scan), stringResource(R.string.scan_qr)) } }
        },
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Done),
        keyboardActions = KeyboardActions { onDone() },
        shape = RoundedCornerShape(16.dp),
    )
}

@Composable
private fun ChannelDialog(initial: String, onScan: () -> Unit, onDismiss: () -> Unit, onConfirm: (String) -> Unit) {
    var input by rememberSaveable(initial) { mutableStateOf(initial) }
    val channel = Mobile.parseChannel(input)
    val confirm = { if (channel.isNotEmpty()) onConfirm(channel) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.send_to_channel)) },
        text = { ChannelField(input, { input = it }, confirm, onScan) },
        confirmButton = { Button(confirm, enabled = channel.isNotEmpty()) { Text(stringResource(R.string.send)) } },
        dismissButton = { PlainButton(stringResource(R.string.cancel), onClick = onDismiss) },
    )
}

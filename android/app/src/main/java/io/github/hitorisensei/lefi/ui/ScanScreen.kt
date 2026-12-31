package io.github.hitorisensei.lefi.ui

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.provider.Settings
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.RequestPermission
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.compose.LifecycleResumeEffect
import com.google.zxing.BarcodeFormat
import com.journeyapps.barcodescanner.BarcodeView
import com.journeyapps.barcodescanner.DefaultDecoderFactory
import io.github.hitorisensei.lefi.R
import io.github.hitorisensei.lefi.go.mobile.Mobile

@Composable
fun ScanScreen(onScanned: (channel: String) -> Unit, onClose: () -> Unit) {
    val context = LocalContext.current
    fun hasCamera() = context.checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED
    var allowed by remember { mutableStateOf(hasCamera()) }
    var wrongCode by remember { mutableStateOf(false) }
    val ask = rememberLauncherForActivityResult(RequestPermission()) { allowed = it }

    BackHandler(onBack = onClose)
    LaunchedEffect(Unit) { if (!allowed) ask.launch(Manifest.permission.CAMERA) }
    LifecycleResumeEffect(Unit) {
        allowed = hasCamera() // could have been changed in the settings
        onPauseOrDispose {}
    }

    Column(
        Modifier
            .fillMaxSize()
            .background(MaterialTheme.colorScheme.background)
            .safeDrawingPadding()
            .padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (allowed) {
            Box(Modifier.weight(1f).clip(RoundedCornerShape(28.dp))) {
                Camera { text ->
                    val channel = Mobile.parseChannel(text)
                    if (channel.isEmpty()) wrongCode = true else onScanned(channel)
                }
            }
            Text(
                stringResource(if (wrongCode) R.string.scan_not_lefi else R.string.scan_hint),
                color = if (wrongCode) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.Center,
            )
        } else {
            Zone(Modifier.weight(1f)) {
                ZoneIcon(R.drawable.ic_scan)
                Text(stringResource(R.string.scan_no_camera), textAlign = TextAlign.Center)
            }
            MainButton(stringResource(R.string.open_settings)) {
                val app = Uri.fromParts("package", context.packageName, null)
                context.startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, app))
            }
        }
        PlainButton(stringResource(R.string.cancel), onClick = onClose)
    }
}

@Composable
private fun Camera(onText: (String) -> Unit) {
    val currentOnText by rememberUpdatedState(onText)
    var view by remember { mutableStateOf<BarcodeView?>(null) }
    AndroidView(
        factory = { context ->
            BarcodeView(context).apply {
                decoderFactory = DefaultDecoderFactory(listOf(BarcodeFormat.QR_CODE))
                decodeContinuous { result -> currentOnText(result.text.orEmpty()) }
                view = this
            }
        },
        modifier = Modifier.fillMaxSize(),
    )
    LifecycleResumeEffect(view) {
        view?.resume()
        onPauseOrDispose { view?.pause() }
    }
}

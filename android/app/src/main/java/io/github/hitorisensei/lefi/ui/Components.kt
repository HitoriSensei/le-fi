package io.github.hitorisensei.lefi.ui

import androidx.annotation.DrawableRes
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedSecureTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.PathMeasure
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import io.github.hitorisensei.lefi.R

/** How much of the zone's frame is drawn as progress. */
sealed interface Frame {
    data object Plain : Frame
    data object Busy : Frame
    data class Progress(val fraction: Float) : Frame
}

private val ZoneRadius = 28.dp

/**
 * The dashed drop zone from le-fi's upload page. Its frame doubles as the
 * progress bar.
 */
@Composable
fun Zone(
    modifier: Modifier = Modifier,
    frame: Frame = Frame.Plain,
    onClick: (() -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val dashes = MaterialTheme.colorScheme.outline
    val accent = MaterialTheme.colorScheme.primary
    val fraction by animateFloatAsState((frame as? Frame.Progress)?.fraction ?: 0f, label = "progress")
    val turn = if (frame == Frame.Busy) {
        rememberInfiniteTransition(label = "busy")
            .animateFloat(0f, 1f, infiniteRepeatable(tween(2400, easing = LinearEasing)), label = "turn")
    } else null
    val path = Path()
    val segment = Path()
    val measure = PathMeasure()
    Column(
        modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(ZoneRadius))
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .drawBehind {
                val width = 2.5.dp.toPx()
                path.rewind()
                path.addRoundRect(
                    RoundRect(width / 2, width / 2, size.width - width / 2, size.height - width / 2, CornerRadius(ZoneRadius.toPx())),
                )
                val dash = PathEffect.dashPathEffect(floatArrayOf(9.dp.toPx(), 7.dp.toPx()))
                drawPath(path, dashes, style = Stroke(width, pathEffect = dash))

                measure.setPath(path, false)
                val length = measure.length
                segment.rewind()
                if (turn != null) {
                    val from = turn.value * length
                    val to = from + length * 0.18f
                    measure.getSegment(from, minOf(to, length), segment, true)
                    if (to > length) measure.getSegment(0f, to - length, segment, true)
                } else if (fraction > 0f) {
                    measure.getSegment(0f, fraction * length, segment, true)
                }
                drawPath(segment, accent, style = Stroke(width * 1.6f, cap = StrokeCap.Round))
            }
            .padding(24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp, Alignment.CenterVertically),
        horizontalAlignment = Alignment.CenterHorizontally,
        content = content,
    )
}

@Composable
fun ZoneIcon(@DrawableRes icon: Int, tint: Color = MaterialTheme.colorScheme.primary) {
    Icon(painterResource(icon), null, Modifier.size(56.dp), tint)
}

@Composable
fun MainButton(text: String, modifier: Modifier = Modifier, enabled: Boolean = true, onClick: () -> Unit) {
    Button(onClick, modifier.fillMaxWidth().heightIn(min = 52.dp), enabled) { Text(text) }
}

@Composable
fun SecondButton(text: String, modifier: Modifier = Modifier, enabled: Boolean = true, onClick: () -> Unit) {
    OutlinedButton(
        onClick,
        modifier.fillMaxWidth().heightIn(min = 52.dp),
        enabled,
        colors = ButtonDefaults.outlinedButtonColors(contentColor = MaterialTheme.colorScheme.onSurface),
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
    ) { Text(text) }
}

/** A button without a frame, in the regular text color. */
@Composable
fun PlainButton(text: String, modifier: Modifier = Modifier, enabled: Boolean = true, onClick: () -> Unit) {
    TextButton(
        onClick,
        modifier.heightIn(min = 48.dp),
        enabled,
        colors = ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.onSurface),
    ) { Text(text) }
}

@Composable
fun PasswordField(password: TextFieldState, label: String, onDone: () -> Unit = {}) {
    OutlinedSecureTextField(
        password,
        Modifier.fillMaxWidth(),
        label = { Text(label) },
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Done),
        onKeyboardAction = { onDone() },
        shape = RoundedCornerShape(16.dp),
    )
}

/** Asks for a password. When it's [optional], an empty one is fine too. */
@Composable
fun PasswordDialog(title: String, confirm: String, optional: Boolean, onDismiss: () -> Unit, onConfirm: (String) -> Unit) {
    val password = rememberTextFieldState()
    val valid = optional || password.text.isNotEmpty()
    val confirmed = { onConfirm(password.text.toString()) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            PasswordField(
                password,
                stringResource(if (optional) R.string.password_optional else R.string.password),
                onDone = { if (valid) confirmed() },
            )
        },
        confirmButton = { Button(confirmed, enabled = valid) { Text(confirm) } },
        dismissButton = { PlainButton(stringResource(R.string.cancel), onClick = onDismiss) },
    )
}

@Composable
fun Centered(content: @Composable () -> Unit) = Box(Modifier.fillMaxWidth(), Alignment.Center) { content() }

package io.github.hitorisensei.lefi.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color

// The colors of le-fi's upload page.
private val Orange = Color(0xFFF6821F)
private val OnOrange = Color(0xFF1A0E03)

private val Dark = darkColorScheme(
    primary = Orange,
    onPrimary = OnOrange,
    background = Color(0xFF0F1115),
    onBackground = Color(0xFFE8E8EA),
    surface = Color(0xFF0F1115),
    onSurface = Color(0xFFE8E8EA),
    onSurfaceVariant = Color(0xFF9BA0AC),
    surfaceContainer = Color(0xFF1A1D24),
    surfaceContainerHigh = Color(0xFF1A1D24),
    surfaceContainerHighest = Color(0xFF252932),
    outline = Color(0xFF4A4F5C),
    outlineVariant = Color(0xFF2C313B),
    error = Color(0xFFEF6B6B),
)

private val Light = lightColorScheme(
    primary = Orange,
    onPrimary = OnOrange,
    background = Color.White,
    onBackground = Color(0xFF14161B),
    surface = Color.White,
    onSurface = Color(0xFF14161B),
    onSurfaceVariant = Color(0xFF5C6270),
    surfaceContainer = Color(0xFFF2F3F5),
    surfaceContainerHigh = Color.White,
    surfaceContainerHighest = Color(0xFFE6E8EC),
    outline = Color(0xFF9BA0AC),
    outlineVariant = Color(0xFFDCDFE5),
    error = Color(0xFFB3261E),
)

@Composable
fun LeFiTheme(content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = if (isSystemInDarkTheme()) Dark else Light, content = content)
}

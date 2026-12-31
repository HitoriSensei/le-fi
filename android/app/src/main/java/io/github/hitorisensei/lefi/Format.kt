package io.github.hitorisensei.lefi

import android.content.Context
import android.text.format.Formatter

fun formatProgress(context: Context, bytes: Long, total: Long?): String {
    val done = Formatter.formatShortFileSize(context, bytes)
    return if (total == null) done
    else context.getString(R.string.progress_of, done, Formatter.formatShortFileSize(context, total))
}

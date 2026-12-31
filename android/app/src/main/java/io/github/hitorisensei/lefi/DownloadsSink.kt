package io.github.hitorisensei.lefi

import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.provider.MediaStore.Downloads
import android.webkit.MimeTypeMap
import io.github.hitorisensei.lefi.go.mobile.Sink
import java.io.IOException
import java.time.LocalDate

/** Saves the received file to Downloads, hidden from other apps until it's complete. */
class DownloadsSink(context: Context) : Sink {
    private val resolver = context.contentResolver

    @Volatile
    private var uri: Uri? = null

    override fun create(name: String): Long {
        val filename = name.ifEmpty { "le-fi-${LocalDate.now()}.bin" }
        val values = ContentValues().apply {
            put(Downloads.DISPLAY_NAME, filename)
            put(Downloads.MIME_TYPE, mimeType(filename))
            put(Downloads.IS_PENDING, 1)
        }
        val uri = resolver.insert(Downloads.EXTERNAL_CONTENT_URI, values) ?: throw IOException("can't create $filename")
        this.uri = uri
        val file = resolver.openFileDescriptor(uri, "w") ?: throw IOException("can't write $filename")
        return file.detachFd().toLong()
    }

    /** Shows the file to other apps and returns it with its final name. */
    fun finish(): ReceivedFile? {
        val uri = uri ?: return null
        resolver.update(uri, ContentValues().apply { put(Downloads.IS_PENDING, 0) }, null, null)
        val columns = arrayOf(Downloads.DISPLAY_NAME, Downloads.MIME_TYPE)
        return resolver.query(uri, columns, null, null, null)?.use {
            if (it.moveToFirst()) ReceivedFile(uri, it.getString(0), it.getString(1)) else null
        }
    }

    fun discard() {
        uri?.let { resolver.delete(it, null, null) }
    }

    private fun mimeType(filename: String): String =
        MimeTypeMap.getSingleton().getMimeTypeFromExtension(filename.substringAfterLast('.', "").lowercase())
            ?: "application/octet-stream"
}

class ReceivedFile(val uri: Uri, val name: String, val mimeType: String?)

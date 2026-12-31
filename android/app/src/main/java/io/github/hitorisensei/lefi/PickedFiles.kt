package io.github.hitorisensei.lefi

import android.content.ContentResolver
import android.content.Context
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.OpenableColumns
import io.github.hitorisensei.lefi.go.mobile.Files
import java.io.FileNotFoundException
import java.time.LocalDate

/** What gets sent: a single file, or a few of them packed into an archive. */
class PickedFiles(
    val name: String,
    val archive: Boolean,
    val entries: List<Entry>,
    /** What the background service needs read access to. */
    val grants: List<Uri>,
    private val resolver: ContentResolver,
) : Files {

    class Entry(val uri: Uri, val path: String, val isDir: Boolean, val size: Long, val modTime: Long)

    val fileCount = entries.count { !it.isDir }

    /** Null when the size of any of them is unknown. */
    val totalSize = entries.filter { !it.isDir }.map { it.size }.takeIf { sizes -> sizes.all { it >= 0 } }?.sum()

    override fun len() = entries.size.toLong()
    override fun path(i: Long) = entries[i.toInt()].path
    override fun isDir(i: Long) = entries[i.toInt()].isDir
    override fun size(i: Long) = entries[i.toInt()].size
    override fun modTime(i: Long) = entries[i.toInt()].modTime
    override fun open(i: Long): Long {
        val uri = entries[i.toInt()].uri
        val file = resolver.openFileDescriptor(uri, "r") ?: throw FileNotFoundException(uri.toString())
        return file.detachFd().toLong()
    }

    companion object {
        fun fromUris(context: Context, uris: List<Uri>): PickedFiles? {
            // Other apps can share anything with us, so let's not touch
            // file:// ones, which could point at our own private files.
            val usable = uris.filter { it.scheme == ContentResolver.SCHEME_CONTENT }
            if (usable.isEmpty()) return null
            val resolver = context.contentResolver
            val taken = mutableSetOf<String>()
            val entries = usable.map { uri ->
                val (name, size) = query(resolver, uri)
                Entry(uri, uniqueName(name, taken), false, size, System.currentTimeMillis())
            }
            val archive = entries.size > 1
            val name = if (archive) "le-fi-${LocalDate.now()}.tar.gz" else entries[0].path
            return PickedFiles(name, archive, entries, usable, resolver)
        }

        /** Lists the whole folder, so this can take a while. */
        fun fromTree(context: Context, tree: Uri): PickedFiles {
            val resolver = context.contentResolver
            val root = DocumentsContract.getTreeDocumentId(tree)
            val (name, _) = query(resolver, DocumentsContract.buildDocumentUriUsingTree(tree, root))
            val entries = mutableListOf<Entry>()
            list(resolver, tree, root, "", entries)
            return PickedFiles("$name.tar.gz", true, entries, listOf(tree), resolver)
        }

        private fun list(resolver: ContentResolver, tree: Uri, parent: String, prefix: String, out: MutableList<Entry>) {
            val columns = arrayOf(
                Document.COLUMN_DOCUMENT_ID,
                Document.COLUMN_DISPLAY_NAME,
                Document.COLUMN_MIME_TYPE,
                Document.COLUMN_SIZE,
                Document.COLUMN_LAST_MODIFIED,
            )
            val folders = mutableListOf<Pair<String, String>>()
            val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, parent)
            val cursor = resolver.query(children, columns, null, null, null) ?: throw FileNotFoundException(prefix)
            cursor.use {
                while (it.moveToNext()) {
                    val id = it.getString(0)
                    val path = prefix + safeName(it.getString(1))
                    val isDir = it.getString(2) == Document.MIME_TYPE_DIR
                    val size = if (it.isNull(3)) -1 else it.getLong(3)
                    out += Entry(DocumentsContract.buildDocumentUriUsingTree(tree, id), path, isDir, size, it.getLong(4))
                    if (isDir) folders += id to "$path/"
                }
            }
            folders.forEach { (id, path) -> list(resolver, tree, id, path, out) }
        }

        private fun query(resolver: ContentResolver, uri: Uri): Pair<String, Long> {
            val columns = arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
            return runCatching {
                resolver.query(uri, columns, null, null, null)?.use {
                    if (!it.moveToFirst()) return@use null
                    safeName(it.getString(0)) to (if (it.isNull(1)) -1 else it.getLong(1))
                }
            }.getOrNull() ?: (safeName(uri.lastPathSegment) to -1L)
        }

        private fun safeName(name: String?): String =
            name.orEmpty().substringAfterLast('/').takeUnless { it.isBlank() || it == "." || it == ".." } ?: "file"

        private fun uniqueName(name: String, taken: MutableSet<String>): String {
            val base = name.substringBeforeLast('.', name)
            val extension = name.removePrefix(base)
            return generateSequence(1) { it + 1 }
                .map { if (it == 1) name else "$base ($it)$extension" }
                .first(taken::add)
        }
    }
}

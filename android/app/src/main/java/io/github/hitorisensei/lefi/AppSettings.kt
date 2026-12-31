package io.github.hitorisensei.lefi

import android.content.Context
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import io.github.hitorisensei.lefi.go.mobile.Mobile

object AppSettings {
    private const val SERVER = "server"
    private const val HIGH_PRIVACY = "high_privacy"

    /** The le-fi server that new links point to. */
    var server by mutableStateOf(Mobile.DefaultServer)
        private set

    /** When off, our addresses and the device's name are kept from the other side. */
    var allowDirect by mutableStateOf(true)
        private set

    private fun preferences(context: Context) = context.getSharedPreferences("settings", Context.MODE_PRIVATE)

    fun load(context: Context) {
        val stored = preferences(context)
        stored.getString(SERVER, null)?.let { applyServer(it) }
        applyAllowDirect(!stored.getBoolean(HIGH_PRIVACY, false))
    }

    /** An empty address brings the default back. Returns false when it isn't valid. */
    fun saveServer(context: Context, address: String): Boolean {
        val new = address.trim().ifEmpty { Mobile.DefaultServer }
        if (!applyServer(new)) return false
        // The default isn't stored, so it can change with an update.
        preferences(context).edit { if (new == Mobile.DefaultServer) remove(SERVER) else putString(SERVER, new) }
        return true
    }

    fun saveAllowDirect(context: Context, allow: Boolean) {
        applyAllowDirect(allow)
        preferences(context).edit { putBoolean(HIGH_PRIVACY, !allow) }
    }

    private fun applyAllowDirect(allow: Boolean) {
        Mobile.setHighPrivacy(!allow)
        allowDirect = allow
    }

    private fun applyServer(address: String): Boolean {
        if (runCatching { Mobile.setServer(address) }.isFailure) return false
        server = address
        return true
    }
}

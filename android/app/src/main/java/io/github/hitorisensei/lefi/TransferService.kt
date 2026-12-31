package io.github.hitorisensei.lefi

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.IBinder
import android.os.PowerManager
import android.text.format.Formatter
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Keeps the app and the CPU running while a transfer waits or runs. */
class TransferService : Service() {
    private val scope = CoroutineScope(Dispatchers.Main.immediate)
    private val notifications by lazy { getSystemService(NotificationManager::class.java) }
    private lateinit var wakeLock: PowerManager.WakeLock

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        val name = getString(R.string.notification_channel)
        notifications.createNotificationChannel(NotificationChannel(CHANNEL, name, NotificationManager.IMPORTANCE_LOW))
        wakeLock = getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "le-fi:transfer")
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_CANCEL) {
            Transfers.cancel()
            return START_NOT_STICKY
        }
        startForeground(NOTIFICATION, notification(Transfers.state.value), ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        val started = Transfers.runPending(applicationContext) {
            // A newer transfer has a newer startId, which keeps us going.
            scope.launch { stopSelf(startId) }
        }
        if (!started) {
            stopSelf(startId)
            return START_NOT_STICKY
        }
        if (!wakeLock.isHeld) {
            @Suppress("WakelockTimeout") // released in onDestroy, Android limits how long we run
            wakeLock.acquire()
            scope.launch { showProgress() }
        }
        return START_NOT_STICKY
    }

    private suspend fun showProgress() {
        Transfers.state.collect {
            if (it is TransferState.Running) notifications.notify(NOTIFICATION, notification(it))
            delay(1000)
        }
    }

    override fun onTimeout(startId: Int, fgsType: Int) {
        Transfers.timeout()
        stopSelf()
    }

    override fun onDestroy() {
        scope.cancel()
        if (wakeLock.isHeld) wakeLock.release()
        val state = Transfers.state.value
        if (!Transfers.visible && (state is TransferState.Done || state is TransferState.Failed)) {
            notifications.notify(RESULT_NOTIFICATION, notification(state))
        }
        super.onDestroy()
    }

    private fun notification(state: TransferState): Notification {
        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE,
        )
        val sending = (state as? TransferState.WithRequest)?.request is Request.Send
        val builder = Notification.Builder(this, CHANNEL)
            .setSmallIcon(if (sending) R.drawable.ic_send else R.drawable.ic_receive)
            .setContentIntent(open)
            .setOnlyAlertOnce(true)
        when (state) {
            is TransferState.Running -> {
                val bytes = state.bytes
                val total = state.total
                builder.setOngoing(true)
                if (state.link == null && bytes == null) {
                    builder.setContentTitle(getString(if (state.request.channel == null) R.string.creating_link else R.string.connecting))
                } else if (bytes == null) {
                    builder.setContentTitle(getString(if (sending) R.string.notification_waiting_send else R.string.notification_waiting_receive))
                    builder.setContentText(state.channel)
                } else {
                    builder.setContentTitle(getString(if (sending) R.string.sending else R.string.receiving))
                    builder.setContentText(formatProgress(this, bytes, total))
                    builder.setProgress(100, if (total != null && total > 0) (bytes * 100 / total).toInt() else 0, total == null)
                }
                val cancel = PendingIntent.getService(
                    this, 0, Intent(this, TransferService::class.java).setAction(ACTION_CANCEL), PendingIntent.FLAG_IMMUTABLE,
                )
                builder.addAction(Notification.Action.Builder(null, getString(R.string.cancel), cancel).build())
            }
            is TransferState.Done -> {
                builder.setAutoCancel(true)
                builder.setContentTitle(getString(if (sending) R.string.sent else R.string.received))
                builder.setContentText(state.file?.name ?: Formatter.formatShortFileSize(this, state.bytes))
            }
            is TransferState.Failed -> {
                builder.setAutoCancel(true)
                builder.setContentTitle(getString(R.string.failed))
            }
            TransferState.Idle -> Unit
        }
        return builder.build()
    }

    companion object {
        private const val CHANNEL = "transfers"
        private const val ACTION_CANCEL = "cancel"
        private const val NOTIFICATION = 1
        const val RESULT_NOTIFICATION = 2
    }
}

package io.github.hitorisensei.lefi

import android.net.DnsResolver
import io.github.hitorisensei.lefi.go.mobile.DNS
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

/** Android's own DNS, so that private DNS and VPNs work as in other apps. */
object AndroidDns : DNS {
    override fun query(packet: ByteArray): ByteArray {
        val result = CompletableFuture<ByteArray>()
        DnsResolver.getInstance().rawQuery(
            null, packet, DnsResolver.FLAG_EMPTY, Runnable::run, null,
            object : DnsResolver.Callback<ByteArray> {
                override fun onAnswer(answer: ByteArray, rcode: Int) {
                    result.complete(answer)
                }

                override fun onError(error: DnsResolver.DnsException) {
                    result.completeExceptionally(error)
                }
            },
        )
        return result.get(5, TimeUnit.SECONDS)
    }
}

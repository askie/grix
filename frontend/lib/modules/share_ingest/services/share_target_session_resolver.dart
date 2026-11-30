import 'package:get/get.dart';

import '../../../data/models/session_model.dart';
import '../../../data/providers/im_service.dart';

class ShareTargetSessionResolver {
  ShareTargetSessionResolver({ImService? imService})
    : _imService = imService ?? Get.find<ImService>();

  final ImService _imService;

  /// Recent sessions that can receive shared content, newest activity first.
  List<SessionModel> recentShareTargets({int limit = 30}) {
    final sessions = _imService.sessions
        .where((session) => session.sessionId.trim().isNotEmpty)
        .toList(growable: false);
    sessions.sort((a, b) => b.activityAt.compareTo(a.activityAt));
    if (sessions.length <= limit) {
      return sessions;
    }
    return sessions.sublist(0, limit);
  }

  String displayTitle(SessionModel session) {
    final title = session.title.trim();
    if (title.isNotEmpty) return title;
    final nickname = session.peerNickname.trim();
    if (nickname.isNotEmpty) return nickname;
    return session.peerId.trim();
  }

  String displaySubtitleKey(SessionModel session) {
    if (session.type == 'group') {
      return 'share_ingest_group_session';
    }
    if (session.peerType == 2) {
      return 'share_ingest_agent_private_session';
    }
    return 'share_ingest_private_session';
  }
}

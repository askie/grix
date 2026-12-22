import 'chat_message_card_data.dart';
import 'chat_message_card_type.dart';

class ChatAgentStatusCardData extends ChatMessageCardData {
  const ChatAgentStatusCardData({
    required this.category,
    required this.status,
    required this.summary,
    this.detailText = '',
    this.referenceId = '',
    this.cardInstanceId = '',
    this.verb = '',
  }) : super(type: ChatMessageCardType.agentStatus);

  final String category;
  final String status;
  final String summary;
  final String detailText;
  final String referenceId;
  final String cardInstanceId;
  final String verb;

  String get displayCategory => category.trim();
  String get displayStatus => status.trim();
  String get displaySummary => summary.trim();
  String get displayDetailText => detailText.trim();
  String get displayReferenceId => referenceId.trim();
  String get displayCardInstanceId => cardInstanceId.trim();
  String get displayVerb => verb.trim().toLowerCase();

  /// 需要作为独立消息留在会话底部、不折叠进更早「打开工作区」卡的
  /// session 结果：状态查询（status/where）与一次性控制（restart/stop）。
  bool get isAppendOnlySessionResult =>
      displayVerb == 'status' ||
      displayVerb == 'where' ||
      displayVerb == 'restart' ||
      displayVerb == 'stop';

  @override
  Map<String, dynamic> toPayload() {
    return <String, dynamic>{
      'category': category,
      'status': status,
      'summary': summary,
      'detail_text': detailText,
      'reference_id': referenceId,
      'card_instance_id': cardInstanceId,
      if (verb.trim().isNotEmpty) 'verb': verb.trim(),
    };
  }
}
